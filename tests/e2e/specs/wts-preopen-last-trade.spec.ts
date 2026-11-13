/** UI + actual Go price handler. The provider fixture reproduces persisted
 * raw D/3m/journal rows; expected prices are never returned as canned DTOs. */
import {test,expect} from '../support/n13-offline';
import {mkdirSync,writeFileSync} from 'node:fs';
import path from 'node:path';
const gateway=process.env.WEB_GATEWAY_URL!;
const proxy=process.env.WTS_PREOPEN_PROXY!;
// 이 스펙은 실제 Go 가격 처리기 대역(WTS_PREOPEN_PROXY = handlers 의 TestPreopenE2EGateway 헬퍼)과 N13 산출물 폴더가 필요하다.
// 적재 시점에는 읽지 않는다(없을 때 목록화 전체가 0건으로 무너지지 않게) — 대신 각 시험이 실행 시점에 사유와 함께 실패한다.
test.beforeEach(()=>{for(const name of ['WTS_PREOPEN_PROXY','N13_ARTIFACT_DIR'])if(!process.env[name])throw new Error(`${name} 미지정 — 이 스펙은 TestPreopenE2EGateway 헬퍼(실제 Go 가격 처리기 대역)와 N13 산출물 폴더가 있어야 실행된다`);});
const out=()=>path.resolve(process.env.N13_ARTIFACT_DIR!,'last-value-evidence');
test.use({video:'off',trace:'off',launchOptions:{executablePath:process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH}});
const cases=[
 {name:'krx-preopen',market:'kr',session:'J',axis:'krx',price:1291000,rate:'6.52',at:'2026-11-11T22:19:00Z',active:null},
 {name:'nxt-preopen',market:'kr',session:'NX',axis:'nxt',price:1290000,rate:'6.44',at:'2026-11-11T22:19:00Z',active:null},
 {name:'unified-preopen',market:'kr',session:'UN',axis:'unified',price:1290000,rate:'6.44',at:'2026-11-11T22:19:00Z',active:null},
 {name:'us-preopen-no-trade',market:'us',session:'regular',axis:'regular',price:355.53,rate:'2.02',at:'2026-11-12T08:59:00Z',active:null},
 {name:'us-after-vs-regular',market:'us',session:'after',axis:'after',price:355.83,rate:'2.10',at:'2026-11-11T23:01:45Z',active:'after'},
];
test('preopen raw zero-volume rows never replace the latest real value or its prior regular basis',async({context})=>{
 test.setTimeout(240_000);mkdirSync(out(),{recursive:true});
 const fixture=new URL(proxy);expect(fixture.hostname).toBe('127.0.0.1');expect(fixture.protocol).toBe('http:');expect(fixture.username).toBe('');
 for(const c of cases){
  const page=await context.newPage();await page.clock.setFixedTime(new Date(c.at));const kr=c.market==='kr',code=kr?'000660':'AAPL';let sends=0;const replies:unknown[]=[];
  page.on('request',r=>{if(r.method()!=='GET'&&/\/orders?\/(?:cash|submit|execute)/.test(r.url()))sends++});
  await page.route('**/api/markets/watchlists/'+(kr?'domestic':'overseas'),r=>r.fulfill({json:{status:'success',data:{entries:[kr?{code,name:'SK하이닉스',exchange:'kospi'}:{symbol:code,name:'Apple',exchange:'NAS'}]}}}));
  await page.route('**/api/markets/overseas/session-authority?*',r=>{const now=Date.parse(c.at)/1000;return r.fulfill({json:{schema_version:1,market:'us',exchange:new URL(r.request().url()).searchParams.get('exchange')??'NAS',state:c.active?'open':'closed',reason:'fixture',as_of:now,valid_until:now+30,active_session:c.active,trading_date:'2026-11-11',session_start_ts:c.active?now-7200:null,calendar_state:c.active?'confirmed_open':'confirmed_closed',basis:'confirmed',slot_generation:'a'.repeat(64),calendar_generation:'b'.repeat(64),authority_generation:'c'.repeat(64)}})});
  await page.route('**/api/markets/realtime/prices?*',async r=>{
   const u=new URL(r.request().url());if(u.searchParams.get('include_stale')!=='true')return r.fulfill({json:{quotes:[{code,present:false}]}});
   u.searchParams.set('fixture_asof',c.at);const response=await r.fetch({url:fixture.origin+'/api/markets/realtime/prices?'+u.searchParams});const body=await response.json();replies.push(body);writeFileSync(path.join(out(),c.name+'.requests.json'),JSON.stringify({request:u.searchParams.toString(),replies},null,2));return r.fulfill({response});
  });
  const stamp=kr?'2026-11-11T10:57:00Z':'2026-11-11T21:57:00Z';
  await page.route('**/api/markets/trends/today?*',r=>r.fulfill({json:{status:'success',data:{market:kr?'domestic':'overseas',date:'2026-11-11',session:kr?({J:'regular',NX:'nxt',UN:'integrated'} as any)[c.session]:c.session,series:[{symbol:kr?'A'+code:code,date:'2026-11-11',points:[0,1,2].map(i=>({timestamp:Date.parse(stamp)-(2-i)*30000,price:c.price-2+i}))}]}}}));
  await page.goto(gateway+(kr?'/trading/markets':'/trading/markets/overseas-stock'));
  if(kr)await page.getByRole('button',{name:({J:'정규장',NX:'NXT',UN:'통합'} as any)[c.session],exact:true}).click();
  const row=page.locator(`[data-desk-symbol="${code}"]`);await expect(row).toContainText(kr?c.price.toLocaleString('en-US'):c.price.toFixed(2));await expect(row).toContainText(c.rate+'%');await row.click();
  await expect(page.locator('[data-desk-current-price]')).toContainText(kr?c.price.toLocaleString('en-US'):c.price.toFixed(2));
  const basis=page.locator('[data-desk-price-source]').first();await expect(basis).toContainText('2026. 11. 11.');await expect(basis).not.toContainText('2026. 11. 12.');
  if(c.axis==='krx'||c.axis==='nxt'||c.axis==='after')await expect(basis).toContainText('장후 체결');
  if(c.axis==='krx')await expect(basis).toContainText('19:57:00');if(c.axis==='unified')await expect(basis).toContainText('19:59:59');
  const expected=replies.flatMap((r:any)=>r.quotes??[]).filter((q:any)=>q.quote_axis===c.axis&&q.price===c.price);expect(expected.length).toBeGreaterThan(0);
  const quote:any=expected.at(-1);expect(quote.price_date).toBe('2026-11-11');expect(quote.previous_close).toBe(kr?1212000:348.5);expect(quote.previous_close_date).toBe('2026-11-10');expect(quote.change_pct).not.toBe(0);
  await expect(page.getByPlaceholder('호가를 클릭하거나 입력')).toHaveValue('');await expect(page.getByRole('button',{name:'주문 전송',exact:true})).toBeDisabled();
  await page.evaluate(()=>{const labels:string[]=[],missing:string[]=[];const check=()=>{const label=document.querySelector('[data-desk-price-source]')?.textContent??'';if(labels.at(-1)!==label)labels.push(label);if(/시세 조회 실패|등락률 없음/.test(document.body.innerText))missing.push(document.body.innerText)};const observer=new MutationObserver(check);observer.observe(document.body,{subtree:true,childList:true,characterData:true});Object.assign(window,{__preopenLabels:labels,__preopenMissing:missing,__preopenObserver:observer});check()});
  await page.waitForTimeout(6500);const observations=await page.evaluate(()=>({labels:(window as any).__preopenLabels,missing:(window as any).__preopenMissing.length}));expect(observations.labels).toHaveLength(1);expect(observations.missing).toBe(0);expect(sends).toBe(0);
  await page.screenshot({path:path.join(out(),c.name+'.png'),fullPage:true});writeFileSync(path.join(out(),c.name+'.json'),JSON.stringify({case:c,replies,observations,sends},null,2));await page.close();
 }
});

// Separate commit for defect12: the normal polled price owner has a market
// trade clock even when no snapshot/stream owner is available.
test('KR and US polled prices always show an hour-old native trade time, separately from retrieval time',async({context})=>{
 test.setTimeout(100_000);
 for(const market of ['kr','us'] as const){
  const kr=market==='kr',code=kr?'000660':'AAPL',price=kr?1290000:355.99,tradeTime=kr?'195959':'165952',caption=kr?'19:59:59':'16:59:52';
  const page=await context.newPage();await page.clock.setFixedTime(new Date('2026-11-11T23:01:45Z'));
  await page.route('**/api/markets/watchlists/'+(kr?'domestic':'overseas'),r=>r.fulfill({json:{status:'success',data:{entries:[kr?{code,name:'SK하이닉스',exchange:'kospi'}:{symbol:code,name:'Apple',exchange:'NAS'}]}}}));
  await page.route('**/api/markets/overseas/session-authority?*',r=>r.fulfill({json:{schema_version:1,market:'us',exchange:new URL(r.request().url()).searchParams.get('exchange')??'NAS',state:'open',reason:'fixture',as_of:Date.parse('2026-11-11T23:01:45Z')/1000,valid_until:Date.parse('2026-11-11T23:02:15Z')/1000,active_session:'after',trading_date:'2026-11-11',session_start_ts:Date.parse('2026-11-11T21:00:00Z')/1000,calendar_state:'confirmed_open',basis:'confirmed',slot_generation:'a'.repeat(64),calendar_generation:'b'.repeat(64),authority_generation:'c'.repeat(64)}}));
  let polls=0;
  await page.route('**/api/markets/realtime/prices?*',r=>{const u=new URL(r.request().url());if(u.searchParams.get('include_stale')==='true')return r.fulfill({json:{source:'fixture-no-snapshots',market,quote_axis:u.searchParams.get(kr?'venue':'session'),quotes:[]}});polls++;return r.fulfill({json:{quotes:[{code,present:true,market:kr?'kospi':'us-nasdaq',feed_mode:kr?'unified':undefined,session_code:kr?'nxt_after':'after',date:'20261111',trade_time:tradeTime,kor_date:kr?undefined:'20261112',kor_time:kr?undefined:'065952',tz:kr?'Asia/Seoul':'America/New_York',recv_ts:1794434395775,price,change:kr?78000:7.48,change_pct:kr?6.44:2.15,trade_volume:1,acc_volume:10000,open:price-1,high:price+1,low:price-2}]}})});
  await page.route('**/*',r=>r.request().resourceType()==='eventsource'?r.fulfill({contentType:'text/event-stream',body:': no native stream owner\n\n'}):r.fallback());
  await page.goto(gateway+(kr?'/trading/markets':'/trading/markets/overseas-stock'));
  const row=page.locator(`[data-desk-symbol="${code}"]`);await expect(row).toContainText(kr?'1,290,000':'355.99');await row.click();
  await expect(page.locator('[data-desk-current-price]')).toContainText(kr?'1,290,000':'355.99');
  const basis=page.locator('[data-desk-price-source]').first();await expect(basis).toContainText(caption);await expect(basis).toContainText(kr?'KST':'ET');await expect(row).toContainText(caption);await expect(page.getByText(/최근 조회/).first()).toContainText('08:01');
  const before=await basis.innerText();await page.waitForTimeout(16000);expect(await basis.innerText()).toBe(before);await expect(row).toContainText(caption);expect(polls).toBeGreaterThan(1);
  await page.screenshot({path:path.join(out(),market+'-polled-old-trade.png'),fullPage:true});writeFileSync(path.join(out(),market+'-polled-old-trade.json'),JSON.stringify({price,tradeTime,caption,polls,label:await basis.innerText(),retrieval:'08:01 KST'},null,2));await page.close();
 }
});

// Intraday counterexample: stale per-axis cache, a live integrated trade, and
// the already requested axis chart observation. No extra provider request.
test('intraday axis observations follow their own cadence and stalled axes disclose the live fallback',async({context})=>{
 test.setTimeout(240_000);
 const destination=path.resolve(process.env.N13_ARTIFACT_DIR!,'last-value-evidence');mkdirSync(destination,{recursive:true});
 const at='2026-11-12T01:51:22Z',stamp=Date.parse('2026-11-12T00:00:00Z')/1000;
 for(const mode of ['chart-updating','axis-stalled'] as const)for(const axis of ['J','NX','UN'] as const){
  const page=await context.newPage();await page.clock.setFixedTime(new Date(at));let sends=0;
  page.on('request',r=>{if(r.method()!=='GET'&&/\/orders?\/(?:cash|submit|execute)/.test(r.url()))sends++});
  await page.route('**/api/markets/watchlists/domestic',r=>r.fulfill({json:{status:'success',data:{entries:[{code:'000660',name:'SK하이닉스',exchange:'kospi'}]}}}));
  await page.route('**/api/markets/realtime/prices?*',async r=>{
   const u=new URL(r.request().url());if(u.searchParams.get('include_stale')!=='true')return r.fulfill({json:{quotes:[{code:'000660',present:false}]}});
   u.searchParams.set('fixture_case','intraday-stalled');
   return r.fulfill({response:await r.fetch({url:proxy+'/api/markets/realtime/prices?'+u.searchParams})});
  });
  await page.route('**/api/markets/realtime/daily-candles/000660?*',r=>{
   const market=new URL(r.request().url()).searchParams.get('market')??'UN';const fresh=mode==='chart-updating';const price=fresh?(market==='NX'?1286000:1284000):(market==='NX'?1274000:1271000);
   return r.fulfill({json:{source:'history-cache:KIS',stock_code:'000660',venue:market==='J'?'krx':market==='NX'?'nxt':'unified',period:'D',candles:[{ts:stamp-86400,date:'20261111',o:1206000,h:1290000,l:1193000,c:1277000,v:3440919,unsettled:false},{ts:stamp,date:'20261112',o:1277000,h:1312000,l:1254000,c:price,v:1187263,unsettled:true}],count:2,current_bar_state:'present',current_bar_ts:stamp,expected_bucket:'2026-11-12',state_as_of:fresh?'2026-11-12T01:50:25Z':'2026-11-12T00:15:10Z',trading_date:'2026-11-12',expected_source_axis:market==='J'?'K':market==='NX'?'N':'U',current_bar_source:'history-cache:KIS',current_bar_finality:'forming',live_leg_outcome:'bars',live_leg_rows:2,cache_verified:false,provider_error_class:'unverified',provider_failure_reason:'확정 대기',error:'',empty_kind:null,empty_reason:null}});
  });
  await page.route('**/api/markets/trends/today?*',r=>r.fulfill({json:{status:'success',data:{market:'domestic',date:'2026-11-12',series:[{symbol:'A000660',date:'2026-11-12',session:axis==='J'?'regular':axis==='NX'?'nxt':'integrated',points:[0,1,2].map(i=>({timestamp:Date.parse(at)-(2-i)*30000,price:1284000+i*1000}))}]}}}));
  await page.route('**/*',r=>r.request().resourceType()==='eventsource'?r.fulfill({contentType:'text/event-stream',body:': fixture snapshots only\n\n'}):r.fallback());
  await page.goto(gateway+'/trading/markets');await page.getByRole('button',{name:({J:'정규장',NX:'NXT',UN:'통합'})[axis],exact:true}).click();
  const own=mode==='chart-updating'&&axis!=='UN',price=own?(axis==='NX'?1286000:1284000):1285000,rate=own?(axis==='NX'?'0.70':'0.55'):'0.63';
  const row=page.locator('[data-desk-symbol="000660"]');await expect(row).toContainText(price.toLocaleString('en-US'));await expect(row).toContainText(rate+'%');await row.click();
  await expect(page.locator('[data-desk-current-price]')).toContainText(price.toLocaleString('en-US'));
  const label=page.locator('[data-desk-price-source]').first();await expect(label).toContainText(own?'10:50:25':'10:51:02');await expect(label).not.toContainText('19:57');await expect(label).not.toContainText('09:15');
  if(own)await expect(label).toContainText('일봉 시세 · 관측');else if(axis!=='UN')await expect(label).toContainText('통합 체결');
  await expect(row).toContainText(own?'10:50:25':'10:51:02');
  await expect(page.getByPlaceholder('호가를 클릭하거나 입력')).toHaveValue('');await expect(page.getByRole('button',{name:'주문 전송',exact:true})).toBeDisabled();
  await page.evaluate(()=>{const labels:string[]=[],observer=new MutationObserver(()=>{const text=document.querySelector('[data-desk-price-source]')?.textContent??'';if(labels.at(-1)!==text)labels.push(text)});labels.push(document.querySelector('[data-desk-price-source]')?.textContent??'');observer.observe(document.body,{subtree:true,childList:true,characterData:true});Object.assign(window,{__intradayLabels:labels,__intradayObserver:observer})});
  await page.waitForTimeout(6500);const labels=await page.evaluate(()=>(window as any).__intradayLabels);expect(labels).toHaveLength(1);expect(sends).toBe(0);
  await page.screenshot({path:path.join(destination,mode+'-'+axis+'.png'),fullPage:true});writeFileSync(path.join(destination,mode+'-'+axis+'.json'),JSON.stringify({mode,axis,price,rate,labels,sends},null,2));await page.close();
 }
});

// Three ordinary polling cycles at 19:00: the real KRX trade clock is fixed
// even though integrated trades and retrieval timestamps keep advancing.
test('r2 closed regular axis keeps its actual trade label through three normal polling cycles',async({context})=>{
 test.setTimeout(120_000);const page=await context.newPage();await page.clock.install({time:new Date('2026-11-12T10:00:00Z')});
 let successful=0,sends=0;
 page.on('request',r=>{if(r.method()!=='GET'&&/\/orders?\/(?:cash|submit|execute)/.test(r.url()))sends++});
 await page.route('**/api/markets/watchlists/domestic',r=>r.fulfill({json:{status:'success',data:{entries:[{code:'000660',name:'SK하이닉스',exchange:'kospi'}]}}}));
 await page.route('**/api/markets/realtime/prices?*',async r=>{
  const u=new URL(r.request().url());if(u.searchParams.get('include_stale')!=='true')return r.fulfill({json:{quotes:[{code:'000660',present:false}]}});
  u.searchParams.set('fixture_asof',await page.evaluate(()=>new Date().toISOString()));u.searchParams.set('fixture_case','r2-closed');
  const response=await r.fetch({url:proxy+'/api/markets/realtime/prices?'+u.searchParams});expect(response.status()).toBe(200);successful++;return r.fulfill({response});
 });
 await page.route('**/api/markets/trends/today?*',r=>r.fulfill({json:{status:'success',data:{market:'domestic',date:'2026-11-12',series:[{symbol:'A000660',date:'2026-11-12',session:'regular',points:[0,1,2].map(i=>({timestamp:Date.parse('2026-11-12T06:30:00Z')-(2-i)*30000,price:1271000+i}))}]}}}));
 await page.route('**/*',r=>r.request().resourceType()==='eventsource'?r.fulfill({contentType:'text/event-stream',body:': fixture polling\n\n'}):r.fallback());
 await page.goto(gateway+'/trading/markets');await page.getByRole('button',{name:'정규장',exact:true}).click();
 const row=page.locator('[data-desk-symbol="000660"]');await expect(row).toContainText('1,271,000');await row.click();
 const label=page.locator('[data-desk-price-source]').first();await expect(label).toContainText('15:30:00');await expect(label).not.toContainText('통합 체결');const initial=await label.innerText();
 await page.evaluate(()=>{const labels:string[]=[document.querySelector('[data-desk-price-source]')?.textContent??''];const observer=new MutationObserver(()=>{const text=document.querySelector('[data-desk-price-source]')?.textContent??'';if(labels.at(-1)!==text)labels.push(text)});observer.observe(document.body,{subtree:true,childList:true,characterData:true});Object.assign(window,{__r2Labels:labels,__r2Observer:observer})});
 const cycles=[];
 for(let cycle=1;cycle<=3;cycle++){
  const before=successful;await page.clock.fastForward(60_000);await expect.poll(()=>successful,{timeout:15000}).toBeGreaterThan(before);
  await expect(label).toHaveText(initial);await expect(row).toContainText('1,271,000');await expect(page.locator('[data-desk-current-price]')).toContainText('1,271,000');cycles.push({cycle,successful,label:await label.innerText()});
 }
 const labels=await page.evaluate(()=>(window as any).__r2Labels);expect(labels).toHaveLength(1);expect(sends).toBe(0);
 await expect(page.getByPlaceholder('호가를 클릭하거나 입력')).toHaveValue('');await expect(page.getByRole('button',{name:'주문 전송',exact:true})).toBeDisabled();
 const destination=path.resolve(process.env.N13_ARTIFACT_DIR!,'last-value-evidence');mkdirSync(destination,{recursive:true});await page.screenshot({path:path.join(destination,'closed-three-cycles.png'),fullPage:true});writeFileSync(path.join(destination,'closed-three-cycles.json'),JSON.stringify({cycles,labels,sends},null,2));await page.close();
});

test('US daytime keeps the native ET date while the corrected prior regular close survives raw polling',async({context})=>{
 test.setTimeout(90_000);const page=await context.newPage();const at='2026-11-12T01:01:05Z';await page.clock.setFixedTime(new Date(at));
 await page.route('**/api/markets/watchlists/overseas',r=>r.fulfill({json:{status:'success',data:{entries:[{symbol:'AAPL',name:'Apple',exchange:'NAS'}]}}}));
 await page.route('**/api/markets/overseas/session-authority?*',r=>{const now=Date.parse(at)/1000;return r.fulfill({json:{schema_version:1,market:'us',exchange:new URL(r.request().url()).searchParams.get('exchange')??'NAS',state:'open',reason:'fixture',as_of:now,valid_until:now+30,active_session:'daytime',trading_date:'2026-11-12',session_start_ts:now-65,calendar_state:'confirmed_open',basis:'confirmed',slot_generation:'a'.repeat(64),calendar_generation:'b'.repeat(64),authority_generation:'c'.repeat(64)}})});
 const responses:any[]=[];let polls=0;
 await page.route('**/api/markets/realtime/prices?*',async r=>{
  const u=new URL(r.request().url());
  if(u.searchParams.get('include_stale')!=='true'){polls++;return r.fulfill({json:{quotes:[{code:'AAPL',present:true,market:'us-nasdaq',session_code:'daytime',date:'20261111',trade_time:'200100',kor_date:'20261112',kor_time:'100100',tz:'America/New_York',recv_ts:Date.parse(at),price:356.01,change:7.51,change_pct:2.15,trade_volume:1,acc_volume:1000,open:355.6,high:357,low:355.3}]}})}
  u.searchParams.set('fixture_case','us-reference');u.searchParams.set('fixture_asof',at);const response=await r.fetch({url:proxy+'/api/markets/realtime/prices?'+u.searchParams});responses.push(await response.json());return r.fulfill({response});
 });
 await page.route('**/*',r=>r.request().resourceType()==='eventsource'?r.fulfill({contentType:'text/event-stream',body:': raw polling fixture\n\n'}):r.fallback());
 await page.goto(gateway+'/trading/markets/overseas-stock');const row=page.locator('[data-desk-symbol="AAPL"]');await expect(row).toContainText('356.01');await expect(row).toContainText('0.14%');await row.click();
 const label=page.locator('[data-desk-price-source]').first();await expect(label).toContainText('2026. 11. 11. 20:01:00 ET');await expect(label).not.toContainText('2026. 11. 12.');
 const q=responses.flatMap(r=>r.quotes??[]).find(q=>q.previous_close===355.53);expect(q).toBeTruthy();expect(q.reference_trading_date).toBe('2026-11-12');expect(q.previous_close_date).toBe('2026-11-11');expect(q.price_date).toBe('2026-11-11');expect(q.change_pct).toBeCloseTo(0.48/355.53*100,10);
 const before=await label.innerText();await page.waitForTimeout(16000);await expect(row).toContainText('0.14%');await expect(row).not.toContainText('2.15%');expect(await label.innerText()).toBe(before);expect(polls).toBeGreaterThan(1);
 const destination=path.resolve(process.env.N13_ARTIFACT_DIR!,'last-value-evidence');mkdirSync(destination,{recursive:true});await page.screenshot({path:path.join(destination,'us-reference.png'),fullPage:true});writeFileSync(path.join(destination,'us-reference.json'),JSON.stringify({responses,polls,label:await label.innerText()},null,2));await page.close();
});
