/** Last recorded display uses one fixture/expectation path for both markets. No order sends. */
import { test, expect } from '../support/n13-offline';
import { mkdirSync, writeFileSync } from 'node:fs';
import path from 'node:path';
const out=path.resolve(__dirname,'../../../.sol-logs/WTS-LAST-VALUE-2');
const gateway=process.env.WEB_GATEWAY_URL!;
test.use({video:'off',trace:'off',launchOptions:{executablePath:process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH}});
const cases=[
 {name:'kr-regular',market:'kr',session:'J',at:'2026-11-11T17:42:00Z',active:null,price:1291000},
 {name:'kr-nxt',market:'kr',session:'NX',at:'2026-11-11T17:42:00Z',active:null,price:1290000},
 {name:'kr-unified',market:'kr',session:'UN',at:'2026-11-11T17:42:00Z',active:null,price:1290500},
 {name:'us-daytime',market:'us',session:'daytime',at:'2026-11-12T06:00:00Z',active:'daytime',price:350.81},
 {name:'us-pre',market:'us',session:'premarket',at:'2026-11-12T09:00:01Z',active:'premarket',price:350.82},
 {name:'us-regular',market:'us',session:'regular',at:'2026-11-12T15:30:00Z',active:'regular',price:350.83},
 {name:'us-after',market:'us',session:'after',at:'2026-11-12T22:10:00Z',active:'after',price:350.84},
 {name:'kr-weekend',market:'kr',session:'UN',at:'2026-11-14T01:00:00Z',active:null,price:1290500},
 {name:'us-after-end',market:'us',session:'after',at:'2026-11-12T02:00:00Z',active:null,price:350.84},
 {name:'us-kst-midnight',market:'us',session:'regular',at:'2026-11-11T15:00:01Z',active:'regular',price:350.83},
 {name:'us-et-midnight',market:'us',session:'after',at:'2026-11-12T05:00:01Z',active:null,price:350.84},
 {name:'us-weekend',market:'us',session:'after',at:'2026-11-14T15:00:00Z',active:null,price:350.84},
 {name:'us-holiday',market:'us',session:'after',at:'2026-11-26T16:00:00Z',active:null,price:350.84},
];
test('selected KR and US axes restore last values before stalled reads and retain their own basis',async({context})=>{
 test.setTimeout(600_000);mkdirSync(out,{recursive:true});
 for(const c of cases){
  const page=await context.newPage();
  await page.clock.setFixedTime(new Date(c.at));
  const kr=c.market==='kr', date=c.name==='us-kst-midnight'?'2026-11-10':'2026-11-11', axis=kr?({J:'krx',NX:'nxt',UN:'unified'} as any)[c.session]:c.session, curveSession=kr?({J:'regular',NX:'nxt',UN:'integrated'} as any)[c.session]:c.session, quoted=kr?(axis==='krx'?'2026-11-11T06:29:59Z':'2026-11-11T10:59:59Z'):c.name==='us-kst-midnight'?'2026-11-10T20:59:59Z':'2026-11-12T00:59:59Z';
  const entries=kr?[
   {code:'000660',name:'SK하이닉스',price:c.price,rate:6.44},{code:'005930',name:'삼성전자',price:208000,rate:4.58},
   {code:'009150',name:'삼성전기',price:944000,rate:7.03},{code:'035420',name:'NAVER',price:195500,rate:1.30},
   {code:'079550',name:'LIG넥스원',price:371000,rate:9.44},{code:'086520',name:'에코프로',price:73400,rate:9.88},
  ]:[{code:'AAPL',name:'Apple',price:c.price,rate:1.11},{code:'IBM',name:'IBM',price:210.5,rate:1.2}];
  let empty=false, prices=0,trends=0,orderSends=0,canonicalCompleted=0;
  page.removeAllListeners('request');page.on('request',r=>{if(r.method()!=='GET'&&/\/order\/(?:cash|execute)|\/orders\/submit/.test(r.url()))orderSends++;});
  await page.route('**/api/auth/status',r=>r.fulfill({json:{authenticated:true,mode:'prod',can_switch_mode:false,cooldown_remaining:0}}));
  await page.route('**/api/execution/live-orders',r=>r.fulfill({json:{enabled:true,message:'fixture'}}));
  await page.route('**/api/execution/providers',r=>r.fulfill({json:{providers:[{provider:'kis',label:'한국투자증권',profiles:['prod'],fill_kind:'native'}],default_provider:'kis',default_profile:'prod'}}));
  await page.route('**/api/domestic-stock/order/capability?*',r=>r.fulfill({json:{broker:'kis',profile:'prod',routing_mode:'sor_supported',allowed_venues:['SOR'],default_venue:'SOR',nxt_membership:'Listed',supported_order_types:['limit','market'],broker_capabilities:{routing_mode:'sor_supported',requires_account_auth:true,overseas_reference:false,overseas_session_field:false,products:{}},basis:'confirmed',calendar_state:'KnownClosed',aftermarket_support:null}}));
  await page.route('**/api/markets/watchlists/'+(kr?'domestic':'overseas'),r=>r.fulfill({json:{status:'success',data:{entries:entries.map(e=>kr?{code:e.code,name:e.name,exchange:'kospi'}:{symbol:e.code,name:e.name,exchange:e.code==='IBM'?'NYS':'NAS'})}}}));
  await page.route('**/api/markets/overseas/session-authority?*',r=>{
   const now=Date.parse(c.at)/1000;
   return r.fulfill({json:{schema_version:1,market:'us',exchange:new URL(r.request().url()).searchParams.get('exchange')??'NAS',state:c.active?'open':'closed',reason:'fixture',as_of:now,valid_until:now+30,active_session:c.active,trading_date:c.active?'2026-11-12':date,session_start_ts:c.active?now-1:null,calendar_state:c.active?'confirmed_open':'confirmed_closed',basis:'confirmed',slot_generation:'a'.repeat(64),calendar_generation:'b'.repeat(64),authority_generation:'c'.repeat(64)}});
  });
  await page.route('**/api/markets/realtime/prices?*',async r=>{
   const u=new URL(r.request().url()),codes=(u.searchParams.get('codes')??'').split(',');
   if(u.searchParams.get('include_stale')!=='true')return r.fulfill({json:{quotes:codes.map(code=>({code,present:false}))}});
   prices++;
   if(u.searchParams.get("stored_only")!=="true"){await new Promise(resolve=>setTimeout(resolve,8000));canonicalCompleted++;return r.fulfill({status:503,json:{error:"fixture slow canonical lookup"}}).catch(()=>{});}
   return r.fulfill({json:{source:'ls-last-known',market:c.market,quote_axis:kr?u.searchParams.get('venue'):u.searchParams.get('session'),quotes:empty?[]:entries.filter(e=>codes.includes(e.code)).map(e=>({kind:'snapshot',market:c.market,symbol:e.code,quote_axis:axis,price:e.price,change:e.price-e.price/(1+e.rate/100),change_pct:e.rate,strength:114.73,previous_close:e.price/(1+e.rate/100),open:kr?1188000:346,high:kr?1294000:352,low:kr?1175000:345,volume:1234567,source:'feed_snapshot',price_date:date,quoted_at:quoted,observed_at:quoted,durable_at:quoted,stale_reason:'last_known_snapshot',display_only:true}))}});
  });
  await page.route('**/api/markets/trends/today?*',r=>{trends++;return r.fulfill({json:{status:'success',data:{market:kr?'domestic':'overseas',date,session:curveSession,session_open:c.active!=null,series:empty?[]:entries.map(e=>({symbol:kr?'A'+e.code:e.code,date,session:curveSession,points:[0,1,2].map(i=>({timestamp:Date.parse(quoted)-(2-i)*30000,price:e.price-2+i}))}))}}});});
  await page.route('**/api/markets/realtime/minute-candles/*',r=>{
   if(r.request().method()!=='GET')return r.fallback();
   const u=new URL(r.request().url()),ts=Date.parse(quoted)/1000-540;
   return r.fulfill({json:{source:'history-cache:KIS',venue:({J:'krx',NX:'nxt',UN:'unified'} as any)[u.searchParams.get('market')??'UN'],period:'3m',error:'',as_of:c.at,trading_date:c.at.slice(0,10),window:{start_ts:null,end_ts:null},window_status:'closed_day',coverage_status:'unavailable',current_bar_state:'not_expected',current_bar_ts:null,empty_kind:u.searchParams.has('window')?'cache_unavailable':'',cache_reason:'insufficient_closed_history',candles:u.searchParams.has('window')?[]:[0,1,2].map(i=>({ts:ts+i*180,o:c.price-1,h:c.price+2,l:c.price-2,c:c.price,v:100+i}))}});
  });
  await page.route('**/api/markets/overseas/candles/*',r=>{
   const u=new URL(r.request().url()),period=u.searchParams.get('period')??'D',ts=Date.parse(quoted)/1000-540;
   const available=period==='D'||u.searchParams.has('to')||u.searchParams.has('limit');
   return r.fulfill({json:{source:'history-cache:LS',symbol:'AAPL',exchange:'NAS',exchcd:'82',period,bar_labeling:'interval_start',timezone:'America/New_York',error:'',current_bar_state:'not_expected',empty_kind:available?'':'cache_unavailable',cache_reason:'insufficient_closed_history',candles:!available?[]:[0,1,2].map(i=>({ts:period==='D'?Date.parse(date+'T00:00:00Z')/1000-(2-i)*86400:ts+i*180,o:346,h:352,l:345,c:c.price,v:100+i,local_date:date.replaceAll('-',''),local_time:'195000',trading_date:date,session:c.session,finality:'final'}))}});
  });
  await page.route('**/api/markets/realtime/orderbook?*',async r=>{const u=new URL(r.request().url());if(u.searchParams.get('include_stale')!=='true'){await new Promise(resolve=>setTimeout(resolve,8000));return r.fulfill({status:503,json:{error:'fixture delayed registration'}}).catch(()=>{})}const a=u.searchParams.get('venue')??u.searchParams.get('session');return r.fulfill({json:{market:c.market,quote_axis:a,query_failed:true,orderbooks:[{stock_code:entries[0].code,quote_axis:a,present:true,price_date:date,quoted_at:quoted,source:'feed_snapshot',recv_ts:1,ask_prices:[c.price+1],ask_volumes:[10],bid_prices:[c.price],bid_volumes:[20]}]}})});
  await page.goto(gateway+(kr?'/trading/markets':'/trading/markets/overseas-stock'));
  if(kr) await page.getByRole('button',{name:({J:'정규장',NX:'NXT',UN:'통합'} as any)[c.session],exact:true}).click();
  const rows=page.locator('[data-desk-symbol]');await expect(rows).toHaveCount(entries.length);
  for(const e of entries){const row=page.locator(`[data-desk-symbol="${e.code}"]`);await expect(row).toContainText(e.rate.toFixed(2)+'%');await expect(row).toContainText(kr?e.price.toLocaleString('en-US'):e.price.toFixed(2));await expect(row.locator('svg polyline')).not.toHaveCount(0);}
  await page.locator(`[data-desk-symbol="${entries[0].code}"]`).click();
  await expect(page.locator('[data-desk-current-price]')).toContainText(kr?c.price.toLocaleString('en-US'):c.price.toFixed(2));
  await expect(page.locator('[data-desk-price-source]').first()).toContainText('2026');
  if(!kr&&!c.active)await expect(page.locator('[data-desk-price-source]').first()).toContainText(/^애프터 체결 · 마지막 체결 · 2026\. 11\. \d{2}\. \d{2}:\d{2}:\d{2} ET$/); // 저장 시세의 축·출처·체결 시각(ET). 체결 시각이 있으면 「체결」, 없을 때만 「기록」(db52a8a3)
  expect(canonicalCompleted).toBe(0); // Stored values paint before the stalled optional lookup.
  await expect(page.getByText('114.7% · 마지막',{exact:true}).first()).toBeVisible();
  for(const label of ['시가','고가','저가','거래량'])await expect(page.getByText(`${label} · ${date}`,{exact:true})).toBeVisible();
  await page.getByRole('button',{name:'당일 3분봉',exact:true}).click();
  await expect(page.getByTestId('today-coverage-info')).toContainText('마지막 거래일 · '+date);
  await expect(page.getByText('아직 표시할 거래가 없습니다.',{exact:true})).toHaveCount(0);
  const previous=entries[0].price/(1+entries[0].rate/100);
  const summary=page.getByText(/거래량 가중평균[(]3분 종가[)]/).first();
  await expect(summary).toContainText(kr?previous.toLocaleString('ko-KR'):previous.toFixed(2));
  const axisBox=await page.getByTestId('today-price-axis').boundingBox();
  const cardBox=await page.getByTestId('today-price-axis').locator('xpath=../../..').boundingBox();
  expect(axisBox!.x).toBeGreaterThanOrEqual(cardBox!.x);
  await page.screenshot({path:path.join(out,`after-${c.name}-intraday.png`),fullPage:true});
  await page.getByRole('button',{name:'차트',exact:true}).click();
  await page.getByRole('button',{name:'3',exact:true}).click();
  for(const label of ['시가','고가','저가','거래량'])await expect(page.getByText(`${label} · ${date}`,{exact:true})).toBeVisible();
  await expect(page.getByPlaceholder('호가를 클릭하거나 입력')).toHaveValue('');
  await expect(page.getByRole('button',{name:'주문 전송',exact:true})).toBeDisabled();
  await page.evaluate(closed=>{
   const states:string[]=[],missing:string[]=[];
   // 닫힌 축(c.active==null)은 대기 중 잠깐 나타났다 사라지는 추세 문구도 잡는다(끝 상태 0개 단언만으로는 못 잡음).
   const check=()=>{const text=document.body.innerText;if(/등락률 없음/.test(text)||closed&&(/시세 추이 없음/.test(text)||document.querySelector('[data-desk-spark-note]')))missing.push(text);const state=Array.from(document.querySelectorAll('[data-desk-symbol]')).map(e=>e.textContent).join('|');if(states.at(-1)!==state)states.push(state);};
   const observer=new MutationObserver(check);observer.observe(document.body,{subtree:true,childList:true,characterData:true});Object.assign(window,{__trendMissing:missing,__trendStates:states,__trendObserver:observer});check();
  },c.active==null);
  empty=true;await page.waitForTimeout(c.name==='kr-regular'||c.name==='us-after'?30_000:8500);
  const observations=await page.evaluate(()=>({missing:(window as any).__trendMissing.length,states:(window as any).__trendStates.length}));
  expect(observations.missing).toBe(0);expect(observations.states).toBe(1);expect(orderSends).toBe(0);
  // 요구 7: 조회 장애는 숨기지 않는다 — 저장된 마지막 값(위 단언들)은 그대로 보이고 실패 사실도 함께 보인다.
  // 시세 실패와 호가 실패는 서로 다른 사실이라 각각 단언한다(OR 단언은 한쪽 누락을 가린다).
  await expect(page.locator('[data-desk-price-source]').first()).toContainText('시세 조회 실패');
  await expect(page.locator('[data-desk-price-source]').first()).not.toContainText('저장값을 표시 중'); // 안내 문구는 고정(R6-1)
  await expect(page.locator('.ds-ob-note.ds-down').first()).toContainText(/호가 조회 오류/); // 호가 카드의 실패 사유 줄
  // 닫힌 축: 지난 곡선이 남고 문구 자체가 없다. 열린 축: 빈 응답은 가리지 않고 문구로 밝힌다.
  for(const e of entries)await expect(page.locator(`[data-desk-symbol="${e.code}"] svg polyline`)).not.toHaveCount(0);
  if(c.active==null)await expect(page.locator('[data-desk-spark-note]')).toHaveCount(0);
  else if(c.name==='us-after')await expect(page.locator('[data-desk-spark-note]')).toHaveCount(1); // 30초 대기한 열린 축만 빈 폴이 실제로 돌았다
  await expect(page.getByPlaceholder('호가를 클릭하거나 입력')).toHaveValue('');
  await page.screenshot({path:path.join(out,`after-${c.name}.png`),fullPage:true});
  writeFileSync(path.join(out,`after-${c.name}.json`),JSON.stringify({...c,prices,trends,orderSends,canonicalCompleted,observations,rows:await rows.allTextContents()},null,2));
  await page.close();
 }
});
