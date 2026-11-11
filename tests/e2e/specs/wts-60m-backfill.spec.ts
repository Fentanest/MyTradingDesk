/** R3: real desk interactions, pending→automatic retry→chart; all APIs remain fixture-owned. */
import { test, expect } from '../support/n13-offline';
import { mkdirSync, writeFileSync } from 'node:fs';
import path from 'node:path';
const base=process.env.WEB_GATEWAY_URL ?? 'http://127.0.0.1:18363';
const output=process.env.N13_ARTIFACT_DIR!;
test.use({serviceWorkers:'block',video:'off',trace:'off',launchOptions:process.env.WTS_R3_CHROMIUM_PATH ? {executablePath:process.env.WTS_R3_CHROMIUM_PATH} : {}});
test('60m backfill is visible and completes without another user selection',async({page})=>{
 test.setTimeout(120_000);
 const stocks=[['009150','삼성전기'],['035420','NAVER'],['000660','SK하이닉스'],['005930','삼성전자']];
 const attempts=new Map<string,number>();const results:object[]=[];const starts=new Map<string,number>();const released=new Set<string>();
 const errors:string[]=[];page.on('pageerror',e=>errors.push(e.message));
 await page.route('**/auth/status',r=>r.fulfill({json:{configured:true,authenticated:true,time_anchor:{anchor_id:'a'.repeat(32),server_ms:Date.now()}}}));
 await page.route('**/api/markets/realtime/minute-candles/cancel',r=>r.fulfill({json:{state:'cancelled',gate_closed:true,core_ack:true}}));
 await page.route('**/api/markets/watchlists/domestic',r=>r.fulfill({json:{status:'success',data:{market:'domestic',configured:true,count:4,entries:stocks.map(([code,name])=>({code,name,exchange:'kospi'}))}}}));
 await page.route('**/api/markets/realtime/minute-candles/*',async r=>{
  const url=new URL(r.request().url());if(url.searchParams.get('window')==='today'||url.searchParams.get('period')!=='60m')return r.fallback();
  expect(url.searchParams.get('limit')).toBe('359');
  const code=url.pathname.split('/').at(-1)!;const attempt=(attempts.get(code)??0)+1;attempts.set(code,attempt);
  if(attempt===1){starts.set(code,Date.now());return r.fulfill({status:202,json:{source:'history-cache:KIS',venue:'unified',period:'60m',candles:[],error:'',empty_kind:'history_backfill',empty_reason:'과거 봉 채우는 중',backfill_bars:12,provider_error_class:'unverified',provider_error_message:'history_backfill_in_progress'}});}
  while(!released.has(code))await new Promise(resolve=>setTimeout(resolve,20));
  const candles=Array.from({length:12},(_,i)=>({ts:Date.parse('2026-11-03T00:00:00Z')/1000+i*3600,o:80000+i*10,h:80100+i*10,l:79900+i*10,c:80010+i*10,v:1000,finality:'final',source:'KIS'}));
  return r.fulfill({json:{source:'history-cache:KIS',venue:'unified',period:'60m',candles,error:'',empty_kind:'',empty_reason:''}});
 });
 mkdirSync(output,{recursive:true});
 await page.goto(base+'/trading/markets');
 await page.locator('[data-desk-symbol="009150"]').click();
 await expect(page.locator('[data-desk-selected-code="009150"]')).toBeVisible();
 await page.getByRole('button',{name:'60',exact:true}).click();
 for(const [code] of stocks){
  if(code!=='009150')await page.locator(`[data-desk-symbol="${code}"]`).click();
  const empty=page.locator('[data-desk-chart-empty]');
  await expect(empty).toContainText('과거 봉 채우는 중');
  await expect(empty).toContainText('12봉');
  await expect(empty).not.toContainText('실패');
  await expect.poll(()=>attempts.get(code)).toBe(2);
  await expect(empty).toContainText(/[1-9]\d*초 경과/);
  await page.screenshot({path:path.join(output,`pending-${code}.png`)});
  released.add(code);
  await expect(page.locator('[data-desk-chart-count="12"]')).toBeAttached();
  await expect(empty).toHaveCount(0);
  await page.screenshot({path:path.join(output,`completed-${code}.png`)});
  results.push({code,attempts:attempts.get(code),bars:12,elapsed_ms:Date.now()-starts.get(code)!,condition:'offline controlled pending; includes deliberate screenshot hold'});
 }
 writeFileSync(path.join(output,'pending-results.json'),JSON.stringify({results,errors},null,2));
 expect(errors).toEqual([]);
});


test('R4 60s backfill deadline stops reads, retry recovers, and dragging loads older dates',async({page})=>{
 test.setTimeout(60_000);
 await page.clock.install();
 let pending=true,attempts=0;const history:string[]=[];
 const bars=(date:string,count:number)=>Array.from({length:count},(_,i)=>({ts:Date.parse(date)/1000+i*3600,o:80000+i*10,h:80100+i*10,l:79900+i*10,c:80010+i*10,v:1000,finality:'final',source:'KIS'}));
 await page.route('**/auth/status',r=>r.fulfill({json:{configured:true,authenticated:true,time_anchor:{anchor_id:'a'.repeat(32),server_ms:Date.now()}}}));
 await page.route('**/api/markets/realtime/minute-candles/cancel',r=>r.fulfill({json:{state:'cancelled',gate_closed:true,core_ack:true}}));
 await page.route('**/api/markets/watchlists/domestic',r=>r.fulfill({json:{status:'success',data:{market:'domestic',configured:true,count:1,entries:[{code:'005930',name:'삼성전자',exchange:'kospi'}]}}}));
 await page.route('**/api/markets/realtime/minute-candles/*',r=>{
  const u=new URL(r.request().url());if(u.searchParams.get('period')!=='60m'||u.searchParams.get('window')==='today')return r.fallback();
  if(u.searchParams.has('to')){history.push(u.search);return r.fulfill({json:{venue:'unified',period:'60m',candles:bars('2026-11-02T23:00:00Z',24)}});}
  attempts++;expect(u.searchParams.get('limit')).toBe('359');
  return pending?r.fulfill({status:202,json:{venue:'unified',period:'60m',candles:[],empty_kind:'history_backfill'}}):r.fulfill({json:{venue:'unified',period:'60m',candles:bars('2026-11-03T23:00:00Z',12)}});
 });
 await page.goto(base+'/trading/markets');
 await page.getByRole('button',{name:'60',exact:true}).click();
 const empty=page.locator('[data-desk-chart-empty]');
 await expect(empty).toContainText('과거 봉 채우는 중');
 await page.clock.fastForward(61_000);
 await expect(empty).toContainText('60초');
 const stopped=attempts;await page.clock.fastForward(61_000);expect(attempts).toBe(stopped);
 await page.screenshot({path:path.join(output,'deadline-failed.png')});
 pending=false;await empty.getByRole('button',{name:'다시 시도',exact:true}).click();
 const chart=page.locator('[data-desk-chart-code="005930"][data-desk-chart-timeframe="60m"]');
 await expect(chart).toHaveAttribute('data-desk-chart-count','12');
 await expect(empty).toHaveCount(0);
 const beforeFrom=await chart.getAttribute('data-desk-chart-from');
 const b=(await page.locator('[data-desk-chart-canvas]').boundingBox())!;
 await page.mouse.move(b.x+b.width*0.25,b.y+80);await page.mouse.down();await page.mouse.move(b.x+b.width*0.85,b.y+80,{steps:15});await page.mouse.up();
 await expect(chart).toHaveAttribute('data-desk-chart-count','36');
 expect(Number(await chart.getAttribute('data-desk-chart-from'))).toBeLessThan(Number(beforeFrom));
 expect(history).toHaveLength(1);expect(history[0]).toContain('to=2026-11-04');
 await page.screenshot({path:path.join(output,'deadline-retry-drag.png')});
 writeFileSync(path.join(output,'deadline-drag-results.json'),JSON.stringify({stoppedAttempts:stopped,attempts,history,initialBars:12,expandedBars:36},null,2));
});
