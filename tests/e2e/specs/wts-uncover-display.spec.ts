/** UNCOVER: 열린 축의 추세 수신 장애·호가 실패가 화면에 값으로 보인다. 주문 전송 없음. */
import { test, expect } from '../support/n13-offline';
import { mkdirSync, writeFileSync } from 'node:fs';
import path from 'node:path';
const out=path.resolve(__dirname,'../../.sol-logs/WTS-UNCOVER-DISPLAY');
const gateway=process.env.WEB_GATEWAY_URL!;
test.use({video:'off',trace:'off',launchOptions:{executablePath:process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH}});
const at='2026-11-10T01:10:00Z'; // 화 10:10 KST
const date='2026-11-10';
const entries=[{code:'005930',name:'삼성전자',price:208000},{code:'000660',name:'SK하이닉스',price:1290000}];
async function setup(page:any,opts:{open:boolean;skipped?:Record<string,string>;bookFail?:boolean}){
 await page.clock.setFixedTime(new Date(at));
 await page.route('**/api/auth/status',(r:any)=>r.fulfill({json:{authenticated:true,mode:'prod',can_switch_mode:false,cooldown_remaining:0}}));
 await page.route('**/api/execution/live-orders',(r:any)=>r.fulfill({json:{enabled:true,message:'fixture'}}));
 await page.route('**/api/execution/providers',(r:any)=>r.fulfill({json:{providers:[{provider:'kis',label:'한국투자증권',profiles:['prod'],fill_kind:'native'}],default_provider:'kis',default_profile:'prod'}}));
 await page.route('**/api/markets/watchlists/domestic',(r:any)=>r.fulfill({json:{status:'success',data:{entries:entries.map(e=>({code:e.code,name:e.name,exchange:'kospi'}))}}}));
 await page.route('**/api/markets/realtime/prices?*',(r:any)=>{
  const codes=(new URL(r.request().url()).searchParams.get('codes')??'').split(',');
  return r.fulfill({json:{quotes:codes.map(code=>({code,present:true,price:entries.find(e=>e.code===code)?.price??1,change:0,change_pct:0,feed_mode:'krx'}))}});
 });
 await page.route('**/api/markets/trends/today?*',(r:any)=>r.fulfill({json:{status:'success',data:{market:'domestic',date,session:'integrated',session_open:opts.open,skipped:opts.skipped,
  series:[{symbol:'A005930',date,session:'integrated',points:[0,1,2].map(i=>({timestamp:Date.parse('2026-11-10T00:31:00Z')+i*30000,price:208000+i}))}]}}}));
 if(opts.bookFail)await page.route('**/api/markets/realtime/orderbook?*',(r:any)=>r.fulfill({status:502,json:{market:'kr',quote_axis:'unified',query_failed:true,orderbooks:[{stock_code:'005930',quote_axis:'unified',present:true,price_date:date,quoted_at:'2026-11-10T00:59:00Z',source:'feed_snapshot',ask_prices:[208500],ask_volumes:[3],bid_prices:[208000],bid_volumes:[4],total_bid_volume:4,total_ask_volume:3,recv_ts:1}]}}));
}
test('열린 축 추세 수신 장애는 문구·마지막 기록 시각이 주기 3회 동안 유지되고, 닫힌 축은 문구가 없다',async({page})=>{
 test.setTimeout(240_000);mkdirSync(out,{recursive:true});
 // 게이트웨이는 수신기가 그 종목 구독 적용을 확인해 주지 않으면 bus_quote_absent 를 subscription_unconfirmed 로 내린다(R3-1).
 await setup(page,{open:true,skipped:{A000660:'subscription_unconfirmed',A005930:'bus_read_failed'}});
 await page.goto(gateway+'/trading/markets');
 const note=page.locator('[data-desk-spark-note]');
 await expect(note).toBeVisible({timeout:30_000});
 // 이미 곡선(3점)이 있는 종목의 서버 실패도 가려지지 않고, 정상일 수 있는 무체결은 장애 문구가 아니다.
 await expect(note).toContainText('005930 수신 끊김 · 마지막 기록 09:32 (시세 버스 조회 실패)');
 await expect(note).toContainText('000660 구독 적용 미확인 · 마지막 기록 없음');
 await expect(note).not.toContainText('새 체결 대기');
 await expect(note).not.toContainText('000660 수신 끊김');
 const seen:string[]=[];
 for(let i=0;i<4;i++){seen.push(await note.first().innerText());await page.waitForTimeout(i<3?31_000:0);}
 writeFileSync(path.join(out,'e2e-trend-open.json'),JSON.stringify({seen},null,2));
 expect(new Set(seen).size).toBe(1);
 await page.screenshot({path:path.join(out,'e2e-trend-open.png'),fullPage:true});
 await page.unrouteAll({behavior:'wait'});
 await setup(page,{open:false,skipped:{A000660:'bus_quote_absent'}});
 await page.goto(gateway+'/trading/markets');
 await expect(page.locator('[data-desk-symbol]')).toHaveCount(entries.length);
 await page.waitForTimeout(3000);
 await expect(page.locator('[data-desk-spark-note]')).toHaveCount(0);
 await expect(page.locator('[data-desk-symbol="005930"] svg polyline')).not.toHaveCount(0);
});
test('호가 조회 오류 + 저장 호가 → 호가와 실패 사유가 함께 보인다',async({page})=>{
 test.setTimeout(120_000);mkdirSync(out,{recursive:true});
 await setup(page,{open:true,bookFail:true});
 await page.goto(gateway+'/trading/markets');
 await page.locator('[data-desk-symbol="005930"]').click();
 await expect(page.getByText(/호가 조회 오류/).first()).toBeVisible({timeout:30_000});
 await page.screenshot({path:path.join(out,'e2e-orderbook-failed.png'),fullPage:true});
});

test('정식 시세 조회 지속 실패: 저장값과 실패 문구가 함께 보이고 30초 넘게 흔들리지 않으며, 회복 때 한 번 사라진다',async({page})=>{
 test.setTimeout(240_000);mkdirSync(out,{recursive:true});
 await setup(page,{open:true});
 let failing=true;const reads:{stored:boolean;failing:boolean;at:number}[]=[];
 const row=(code:string,price:number)=>({kind:'snapshot',market:'kr',symbol:code,quote_axis:'unified',price,change:1000,change_pct:0.5,source:'feed_snapshot',price_date:date,quoted_at:'2026-11-10T01:09:30Z',observed_at:'2026-11-10T01:09:30Z',durable_at:'2026-11-10T01:09:30Z',stale_reason:'last_known_snapshot'});
 await page.route('**/api/markets/realtime/prices?*',(r:any)=>{
  const u=new URL(r.request().url());if(u.searchParams.get('include_stale')!=='true')return r.fallback();
  const stored=u.searchParams.get('stored_only')==='true',codes=(u.searchParams.get('codes')??'').split(',');reads.push({stored,failing,at:Date.now()});
  if(!stored&&failing)return r.fulfill({status:503,json:{error:'fixture canonical lookup down'}});
  return r.fulfill({json:{source:'ls-last-known',market:'kr',quote_axis:'unified',quotes:entries.filter(e=>codes.includes(e.code)).map(e=>row(e.code,e.price))}});
 });
 // R4-R7-OTHER-SYMBOL: 다른 종목(000660)의 실제 체결이 계속 들어와도 선택 종목(005930)의 실패 문구는 유지된다.
 let otherFrames=0;
 await page.route('**/api/markets/realtime/stream?*',(r:any)=>{otherFrames++;const t=Date.parse('2026-11-10T01:09:31Z')+otherFrames*1000;const kst=new Date(t+9*3600_000).toISOString().slice(11,19).replaceAll(':','');
  return r.fulfill({contentType:'text/event-stream',body:`retry: 300\ndata: ${JSON.stringify({code:'000660',price:1290000+otherFrames*1000,feed_mode:'unified',present:true,recv_ts:t,trade_volume:3,acc_volume:1000+otherFrames,date:'20261110',trade_time:kst,tz:'Asia/Seoul'})}\n\n`});});
 await page.goto(gateway+'/trading/markets');
 await page.locator('[data-desk-symbol="005930"]').click();
 const source=page.locator('[data-desk-price-source]').first();
 await expect(source).toContainText('시세 조회 실패',{timeout:60_000});
 await expect(page.locator('[data-desk-current-price]')).toContainText('208,000');
 await page.evaluate(()=>{const log:{t:number;text:string}[]=[];const read=()=>document.querySelector('[data-desk-price-source]')?.textContent??'';const check=()=>{const text=read();if(log.at(-1)?.text!==text)log.push({t:Math.round(performance.now()),text});};
  const o=new MutationObserver(check);o.observe(document.body,{subtree:true,childList:true,characterData:true});Object.assign(window,{__quoteLog:log});check();});
 await page.waitForTimeout(65_000); // 정식 조회 30초 주기 2회 + 재연결 시 재조회
 const during=await page.evaluate(()=>(window as any).__quoteLog.slice());
 const otherDuring=otherFrames,otherRow=await page.locator('[data-desk-symbol="000660"]').innerText();
 failing=false;
 await expect(source).not.toContainText('시세 조회 실패',{timeout:45_000});
 await page.waitForTimeout(35_000); // 회복 뒤 다음 주기에도 다시 나타나지 않는다
 const all=await page.evaluate(()=>(window as any).__quoteLog.slice());
 const record={during,all,reads,otherFrames:otherDuring,otherRow};
 writeFileSync(path.join(out,'e2e-quote-lookup-timeline.json'),JSON.stringify(record,null,2));
 await page.screenshot({path:path.join(out,'e2e-quote-lookup-recovered.png'),fullPage:true});
 expect(during.length).toBe(1); // 실패 지속 65초 동안 문구 변화 0
 expect(during[0].text).toContain('· 시세 조회 실패');expect(during[0].text).not.toContain('저장값을 표시 중'); // 고정 안내 문구(R6-1)
 expect(reads.filter(x=>!x.stored&&x.failing).length).toBeGreaterThanOrEqual(2);
 expect(reads.filter(x=>x.stored&&x.failing).length).toBeGreaterThanOrEqual(2); // 저장값 조회 성공이 사이사이 있었다
 expect(otherDuring).toBeGreaterThanOrEqual(3); // 다른 종목 체결이 실패 기간 내내 들어왔다
 expect(otherRow).not.toContain('1,290,000'); // 그 체결이 실제로 채택돼 000660 값이 바뀌었다
 expect(all.length).toBe(2); // 회복 때 한 번만 바뀐다
 expect(all[1].text).not.toContain('시세 조회 실패');
});
test('늦게 도착한 직전 칸 체결은 현재 무거래 칸의 「-」를 풀지 않는다(같은 칸 체결은 반영)',async({page,isMobile})=>{
 test.skip(Boolean(isMobile),'데스크톱 차트 fixture');test.setTimeout(180_000);mkdirSync(out,{recursive:true});
 const nowAt='2026-11-12T01:01:01Z',cell=Date.parse('2026-11-12T01:01:00Z')/1000,first=Date.parse('2026-11-12T00:00:00Z')/1000;
 const results:Record<string,unknown>={};
 // price-only-same-cell: 축·체결 시각·수량 없는 가격 표본이 같은 10:01 칸에 합쳐진다 — 틱 경로의 머리글 DOM 갱신도 「-」.
 for(const [phase,tradeTime] of [['late-prior-cell','100059'],['same-cell','100100'],['price-only-same-cell',null]] as const){
  await page.unrouteAll({behavior:'wait'});
  await setup(page,{open:true});await page.clock.setFixedTime(new Date(nowAt));
  await page.route('**/api/markets/realtime/stream?*',(r:any)=>r.fulfill({contentType:'text/event-stream',body:`retry: 300\ndata: ${JSON.stringify(tradeTime?{code:'005930',price:208300,feed_mode:'unified',present:true,recv_ts:Date.parse(nowAt),trade_volume:3,acc_volume:1000,date:'20261112',trade_time:tradeTime,tz:'Asia/Seoul'}:{code:'005930',price:208300,present:true,recv_ts:Date.parse(nowAt)})}\n\n`}));
  await page.route(/\/api\/markets\/realtime\/minute-candles\//,(r:any)=>{
   if(r.request().method()!=='GET')return r.fallback();
   const u=new URL(r.request().url());
   const n=(cell-first)/60+1;
   return r.fulfill({json:{stock_code:'005930',source:'fixture',venue:'unified',period:u.searchParams.get('period')??'1m',
    candles:Array.from({length:n},(_,i)=>{const last=i===n-1;return {ts:first+i*60,o:208000,h:last?208000:208100,l:last?208000:207900,c:208000,v:last?0:10,finality:last?'forming':'final',capture_coverage:'complete'};}),
    current_bar_state:'present',current_bar_finality:'forming',current_bar_capture_coverage:'complete',expected_source_axis:'U'}});
  });
  await page.goto(gateway+'/trading/markets');
  await page.locator('[data-desk-symbol="005930"]').click();
  await page.locator('[data-desk-timeframe-option="1m"]').click();
  const chart=page.locator('[data-desk-chart-code="005930"][data-desk-chart-timeframe="1m"]');
  await expect.poll(async()=>Number(await chart.getAttribute('data-desk-chart-count'))).toBeGreaterThan(0);
  const header=page.locator('[data-desk-chart-close]');
  const seen:string[]=[];
  for(let i=0;i<6;i++){seen.push((await header.textContent())??'');await page.waitForTimeout(2000);}
  results[phase]={tradeTime,seen,live:await header.getAttribute('data-desk-chart-live')};
  await page.screenshot({path:path.join(out,`e2e-notrade-${phase}.png`),fullPage:true});
  if(phase==='late-prior-cell'){
   expect(new Set(seen).size).toBe(1);expect(seen[0]).toBe('시 - · 고 - · 저 - · 종 -');
   expect(await header.getAttribute('data-desk-chart-live')).toBeNull();
  }else if(phase==='price-only-same-cell'){
   // 틱이 실제로 머리글을 다시 썼고(live=true), 합쳐진 봉이 무거래 행이라 「-」가 유지된다.
   await expect(header).toHaveAttribute('data-desk-chart-live','true');
   expect(new Set(seen).size).toBe(1);expect(seen[0]).toBe('시 - · 고 - · 저 - · 종 -');
   await expect(header).toHaveText('시 - · 고 - · 저 - · 종 -');
  }else{
   // 대조군: 같은 입력 경로로 10:01 칸 안의 체결은 실제로 반영된다(경로가 살아 있음을 증명).
   await expect(header).toHaveAttribute('data-desk-chart-live','true');
   await expect(header).toContainText('종 208,300');
  }
 }
 writeFileSync(path.join(out,'e2e-notrade-late-trade.json'),JSON.stringify(results,null,2));
});
test('정식 조회 지속 실패: 체결이 이어지는 선택 종목·체결 간격이 조회 주기보다 긴 종목 모두 실패 문구 출현 1회·유지·회복 1회, 0.1초 관측 깜빡임 0 (고정 시계)',async({page})=>{
 test.setTimeout(420_000);mkdirSync(out,{recursive:true});
 await setup(page,{open:true});
 let failing=true;const reads:{stored:boolean;failing:boolean;codes:string;t:number}[]=[];const t0=Date.now();
 const prices:Record<string,number>={'005930':208000,'000660':1290000};
 await page.route('**/api/markets/realtime/prices?*',(r:any)=>{
  const u=new URL(r.request().url());if(u.searchParams.get('include_stale')!=='true')return r.fallback();
  const stored=u.searchParams.get('stored_only')==='true',codes=(u.searchParams.get('codes')??'').split(',');reads.push({stored,failing,codes:codes.join(','),t:Date.now()-t0});
  if(!stored&&failing)return r.fulfill({status:503,json:{error:'fixture canonical lookup down'}});
  return r.fulfill({json:{source:'ls-last-known',market:'kr',quote_axis:'unified',quotes:codes.filter(c=>prices[c]).map(c=>({kind:'snapshot',market:'kr',symbol:c,quote_axis:'unified',price:prices[c],change:100,change_pct:0.1,source:'feed_snapshot',price_date:date,quoted_at:'2026-11-10T01:09:30Z',observed_at:'2026-11-10T01:09:30Z',durable_at:'2026-11-10T01:09:30Z',stale_reason:'last_known_snapshot'}))}});
 });
 // 005930: 연결마다(약 0.3초) 실제 체결. 000660: 45초(조회 주기 30초보다 김)마다 실제 체결 1건, 첫 건은 시작 120초 뒤(000660 을 고른 뒤).
 let n=0,slow=0,lastSlow=Date.now();const frames={fast:0,slow:0};
 const trade=(code:string,k:number,price:number)=>{const t=Date.parse('2026-11-10T01:09:31Z')+k*1000;const kst=new Date(t+9*3600_000).toISOString().slice(11,19).replaceAll(':','');
  return `data: ${JSON.stringify({code,price,feed_mode:'unified',present:true,recv_ts:t,trade_volume:3,acc_volume:1000+k,date:'20261110',trade_time:kst,tz:'Asia/Seoul'})}\n\n`;};
 await page.route('**/api/markets/realtime/stream?*',(r:any)=>{n++;frames.fast++;let body=`retry: 300\n`+trade('005930',n,208000+n*10);
  if(Date.now()-lastSlow>=(slow===0?120_000:45_000)){slow++;frames.slow++;lastSlow=Date.now();body+=trade('000660',n,1290000+slow*1000);}
  return r.fulfill({contentType:'text/event-stream',body});});
 await page.goto(gateway+'/trading/markets');
 await page.locator('[data-desk-symbol="005930"]').click();
 const source=page.locator('[data-desk-price-source]').first();
 await expect(source).toContainText('시세 조회 실패',{timeout:60_000});
 // 0.1초마다 + 변경 즉시 출처 줄의 「실패 문구 부분」을 기록한다.
 await page.evaluate(()=>{const log:{t:number;phase:string;notice:string;text:string}[]=[];(window as any).__phase='005930';
  const read=()=>document.querySelector('[data-desk-price-source]')?.textContent??'';
  const check=()=>{const text=read();const i=text.indexOf('시세 조회');const notice=i<0?'':text.slice(i);const last=log.at(-1);if(last?.notice!==notice||last?.phase!==(window as any).__phase)log.push({t:Math.round(performance.now()),phase:(window as any).__phase,notice,text});};
  new MutationObserver(check).observe(document.body,{subtree:true,childList:true,characterData:true});setInterval(check,100);Object.assign(window,{__quoteLog:log,__check:check});check();});
 const phase=(name:string)=>page.evaluate(x=>{(window as any).__phase=x;(window as any).__check();},name);
 const logOf=async(name:string)=>(await page.evaluate(()=>(window as any).__quoteLog.slice())).filter((x:any)=>x.phase===name);
 // 1) 체결이 이어지는 선택 종목 005930 — 95초(실패 정식 조회 3회 이상).
 await page.waitForTimeout(95_000);
 const fast=await logOf('005930');
 // 2) 체결 간격이 조회 주기보다 긴 000660 — 선택 변경 후 65초(그 사이 000660 체결 1건 이상).
 await page.locator('[data-desk-symbol="000660"]').click();await page.waitForTimeout(1_000);await phase('000660');
 await page.waitForTimeout(65_000);
 const slowLog=await logOf('000660');
 // 3) 정식 조회 회복 → 한 번 사라지고 35초 유지(선택 000660).
 await phase('recover');failing=false;
 await expect(source).not.toContainText('시세 조회 실패',{timeout:45_000});
 await page.waitForTimeout(35_000);
 const recover=await logOf('recover');
 const canonical=reads.filter(x=>!x.stored);
 const record={fast,slowLog,recover,frames,canonical:canonical.map(x=>({failing:x.failing,t:x.t}))};
 writeFileSync(path.join(out,'e2e-quote-lookup-no-flicker.json'),JSON.stringify(record,null,2));
 await page.screenshot({path:path.join(out,'e2e-quote-lookup-no-flicker.png'),fullPage:true});
 // 문구 부분이 같은 값으로 되돌아가지 않는다(깜빡임 0): 각 문구 값은 연속된 한 구간에만 나타난다.
 const noFlap=(log:any[])=>log.map(x=>x.notice).every((v,i,all)=>all.indexOf(v)===i);
 expect(canonical.filter(x=>x.failing&&x.t>0).length).toBeGreaterThanOrEqual(4);
 expect(frames.fast).toBeGreaterThan(100);expect(frames.slow).toBeGreaterThanOrEqual(2);
 // 1) 005930: 실패 문구는 계속 있고(빈 문구 없음), 값 종류에 따른 뒷부분 변화는 최대 1회(저장값 → 실시간).
 expect(fast.map((x:any)=>x.notice)).toEqual(['시세 조회 실패']);expect(noFlap(fast)).toBe(true);
 expect(fast.at(-1).notice).toBe('시세 조회 실패'); // 실시간 체결 값을 표시 중 — 「저장값 표시 중」이라 쓰지 않는다
 // 2) 000660: 첫 자기 체결로 표시 값이 저장값 → 실시간으로 바뀌어도 안내 문구는 고정(R6-1).
 expect(slowLog.map((x:any)=>x.notice)).toEqual(['시세 조회 실패']);
 // 3) 회복: 정확히 한 번 사라지고 다시 나타나지 않는다.
 expect(recover.length).toBe(2);expect(recover[0].notice.startsWith('시세 조회 실패')).toBe(true);expect(recover[1].notice).toBe('');
});
test('R6-1 재현 2: 흐르는 시계·요청 축 열림·정식 503 지속·체결 45초 간격·1분봉 폴 — 표시 값이 체결↔1분봉 관측을 오가도 실패 안내는 200초 변경 0, 회복 1회',async({page,isMobile})=>{
 test.skip(Boolean(isMobile),'데스크톱 차트 fixture');test.setTimeout(480_000);mkdirSync(out,{recursive:true});
 const at=Date.parse('2026-11-10T01:09:00Z'); // 화 10:09 KST
 await page.clock.install({time:new Date(at)});
 const t0=Date.now();const fx=()=>at+(Date.now()-t0); // 브라우저 시계와 같은 흐름의 fixture 시각
 let orderSends=0;page.on('request',(r:any)=>{if(r.method()!=='GET'&&/\/order\/(?:cash|execute)|\/orders\/submit/.test(r.url()))orderSends++;});
 await page.route('**/api/auth/status',(r:any)=>r.fulfill({json:{authenticated:true,mode:'prod',can_switch_mode:false,cooldown_remaining:0}}));
 await page.route('**/api/execution/live-orders',(r:any)=>r.fulfill({json:{enabled:true,message:'fixture'}}));
 await page.route('**/api/execution/providers',(r:any)=>r.fulfill({json:{providers:[{provider:'kis',label:'한국투자증권',profiles:['prod'],fill_kind:'native'}],default_provider:'kis',default_profile:'prod'}}));
 await page.route('**/api/markets/watchlists/domestic',(r:any)=>r.fulfill({json:{status:'success',data:{entries:entries.map(e=>({code:e.code,name:e.name,exchange:'kospi'}))}}}));
 await page.route('**/api/markets/trends/today?*',(r:any)=>r.fulfill({json:{status:'success',data:{market:'domestic',date,session:'integrated',session_open:true,series:[]}}}));
 let failing=true;const reads:{stored:boolean;failing:boolean;t:number}[]=[];let last=208000,lastTradeAt=0;const trades:number[]=[];
 await page.route('**/api/markets/realtime/prices?*',(r:any)=>{
  const u=new URL(r.request().url()),codes=(u.searchParams.get('codes')??'').split(',');
  if(u.searchParams.get('include_stale')!=='true')return r.fulfill({json:{quotes:codes.map(code=>({code,present:false}))}});
  const stored=u.searchParams.get('stored_only')==='true';reads.push({stored,failing,t:fx()-at});
  if(!stored&&failing)return r.fulfill({status:503,json:{error:'fixture canonical lookup down'}});
  return r.fulfill({json:{source:'ls-last-known',market:'kr',quote_axis:'unified',quotes:entries.filter(e=>codes.includes(e.code)).map(e=>({kind:'snapshot',market:'kr',symbol:e.code,quote_axis:'unified',price:e.price,change:100,change_pct:0.1,source:'feed_snapshot',price_date:date,quoted_at:'2026-11-10T01:00:30Z',observed_at:'2026-11-10T01:00:30Z',durable_at:'2026-11-10T01:00:30Z',stale_reason:'last_known_snapshot',requested_axis:'unified',requested_axis_open:true,requested_axis_date:date}))}});
 });
 // 005930 체결: 시작 15초 뒤 첫 건, 이후 45초마다 1건.
 await page.route('**/api/markets/realtime/stream?*',(r:any)=>{
  const now=fx();let body='retry: 500\n\n';
  if(now-at>=15_000&&now-lastTradeAt>=45_000){lastTradeAt=now;last+=100;trades.push(now-at);const kst=new Date(now+9*3600_000).toISOString().slice(11,19).replaceAll(':','');
   body=`retry: 500\ndata: ${JSON.stringify({code:'005930',price:last,feed_mode:'unified',present:true,recv_ts:now,trade_volume:3,acc_volume:1000+trades.length,date:'20261110',trade_time:kst,tz:'Asia/Seoul'})}\n\n`;}
  return r.fulfill({contentType:'text/event-stream',body});
 });
 await page.route(/\/api\/markets\/realtime\/minute-candles\//,(r:any)=>{
  if(r.request().method()!=='GET')return r.fallback();
  const u=new URL(r.request().url()),now=fx(),first=Date.parse('2026-11-10T00:00:00Z')/1000,cell=Math.floor(now/60000)*60;const n=(cell-first)/60+1;
  return r.fulfill({json:{stock_code:'005930',source:'fixture',venue:'unified',period:u.searchParams.get('period')??'1m',
   candles:Array.from({length:n},(_,i)=>({ts:first+i*60,o:208000,h:last,l:208000,c:i===n-1?last:208000,v:10,finality:i===n-1?'forming':'final',capture_coverage:'complete'})),
   current_bar_state:'present',current_bar_ts:cell,current_bar_finality:'forming',current_bar_capture_coverage:'complete',expected_source_axis:'U',state_as_of:new Date(now).toISOString(),live_leg_outcome:'bars'}});
 });
 await page.goto(gateway+'/trading/markets');
 await page.locator('[data-desk-symbol="005930"]').click();
 await page.locator('[data-desk-timeframe-option="1m"]').click();
 const source=page.locator('[data-desk-price-source]').first();
 await expect(source).toContainText('시세 조회 실패',{timeout:60_000});
 await page.evaluate(()=>{const log:{t:number;notice:string;text:string}[]=[];
  const read=()=>document.querySelector('[data-desk-price-source]')?.textContent??'';
  const check=()=>{const text=read();const i=text.indexOf('시세 조회');const notice=i<0?'':text.slice(i);const l=log.at(-1);if(l?.text!==text)log.push({t:Math.round(performance.now()),notice,text});};
  new MutationObserver(check).observe(document.body,{subtree:true,childList:true,characterData:true});setInterval(check,100);Object.assign(window,{__log:log});check();});
 await page.waitForTimeout(200_000);
 const during=await page.evaluate(()=>(window as any).__log.slice());
 failing=false;
 await expect(source).not.toContainText('시세 조회 실패',{timeout:45_000});
 await page.waitForTimeout(35_000);
 const all=await page.evaluate(()=>(window as any).__log.slice());
 const changes=(log:any[])=>log.map(x=>x.notice).filter((v:string,i:number,a:string[])=>i>0&&v!==a[i-1]).length;
 const kinds=[...new Set(during.map((x:any)=>x.text.split(' · ')[0]))];
 writeFileSync(path.join(out,'e2e-r6-1-chart-toggle.json'),JSON.stringify({trades,reads,orderSends,kinds,duringChanges:changes(during),allChanges:changes(all),log:all},null,2));
 await page.screenshot({path:path.join(out,'e2e-r6-1-chart-toggle.png'),fullPage:true});
 expect(orderSends).toBe(0);
 expect(trades.length).toBeGreaterThanOrEqual(4);
 expect(reads.filter(x=>!x.stored&&x.failing).length).toBeGreaterThanOrEqual(6);
 expect(kinds.length).toBeGreaterThan(1); // 표시 값(출처 줄 앞부분)이 실제로 체결↔1분봉 관측을 오갔다 — 반례 조건 성립
 expect(changes(during)).toBe(0); // 실패 200초 동안 안내 문구 변경 0
 expect([...new Set(during.map((x:any)=>x.notice))]).toEqual(['시세 조회 실패']);
 expect(changes(all)).toBe(1); // 회복 때 1회
 expect(all.at(-1).notice).toBe('');
});
