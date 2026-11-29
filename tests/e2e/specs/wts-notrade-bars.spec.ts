import { test, expect } from '../support/n13-offline';
import { mkdirSync, writeFileSync } from 'node:fs';
import path from 'node:path';
const base = process.env.WEB_GATEWAY_URL ?? 'http://127.0.0.1:18431';
const phase = process.env.WTS_NOTRADE_PHASE ?? 'after';
const output = process.env.N13_ARTIFACT_DIR!;
const start = Date.parse('2026-11-04T00:00:00Z') / 1000;
const stocks = [['010130','고려아연',1300000],['021240','코웨이',100000],['005930','삼성전자',80000]] as const;
test.use({ serviceWorkers: 'block', video:'off', trace:'off', launchOptions:{executablePath:process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH} });
test('shared no-trade display: two sparse stocks and an active control, 1/3/60m', async ({page,isMobile}) => {
 test.setTimeout(180000); mkdirSync(output,{recursive:true}); const results: object[]=[];
 await page.route('**/auth/status',r=>r.fulfill({json:{configured:true,authenticated:true,time_anchor:{anchor_id:'a'.repeat(32),server_ms:Date.now()}}}));
 await page.route('**/api/markets/watchlists/domestic',r=>r.fulfill({json:{data:{configured:true,entries:stocks.map(([code,name])=>({code,name,exchange:'kospi',symbol_verified:true}))}}}));
 await page.route('**/api/markets/realtime/minute-candles/cancel',r=>r.fulfill({json:{state:'cancelled',gate_closed:true,core_ack:true}}));
 await page.route('**/api/markets/realtime/minute-candles/*',r=>{
   const url=new URL(r.request().url()); if(url.searchParams.get('window')==='today') return r.fallback();
   const code=url.pathname.split('/').at(-1)!;const active=code==='005930'; const price=stocks.find(s=>s[0]===code)?.[2] ?? 80000;
   const step=Number(url.searchParams.get('period')?.replace('m','') ?? 1);const end=start+240*60;
   const minutes=Array.from({length:240},(_,i)=>i).filter(i=>active || i===2 || i===5 || (i>=120&&i<180)).map(i=>({candle:{ts:start+i*60,open:price+i*10,high:price+i*10+100,low:price+i*10-100,close:price+i*10+50,volume:10+i},session:'UN:regular',trading_date:'2026-11-04',finality:'final'}));
   const candles=[];
   for(let i=0;i<240;i+=step){const rows=minutes.filter(m=>m.candle.ts>=start+i*60&&m.candle.ts<start+(i+step)*60).map(m=>m.candle);if(!rows.length || (step>1&&rows.length!==step))continue;const f=rows[0],l=rows.at(-1)!;candles.push({ts:start+i*60,o:f.open,h:Math.max(...rows.map(b=>b.high)),l:Math.min(...rows.map(b=>b.low)),c:l.close,v:rows.reduce((s,b)=>s+b.volume,0),finality:'final'});}
   return r.fulfill({json:{source:'history-cache:KIS',venue:'unified',period:step+'m',candles,error:'',empty_reason:active?'':'일부 데이터 없음',provider_error_class:active?'':'gap',current_bar_state:'not_expected',minute_display:{minutes,api_authority_before:end,sessions:[{session:'UN:regular',trading_date:'2026-11-04',window_start:start,window_end:end,first_trade_ts:minutes[0].candle.ts,api_authority_before:end,complete:true,pagination_complete:true,session_start_reached:true,supply_policy_clear:true,parsing_ok:true}]}}});
 });
 await page.goto(base+'/trading/markets');
 for(const [code,name] of stocks){
   // 모바일은 종목 목록에서 종목을 눌러 상세로 들어간다(목록으로 돌아가려면 다시 연다).
   if(isMobile) await page.goto(base+'/trading/markets');
   await page.locator(`[data-desk-symbol="${code}"]`).click();
   if(isMobile) await expect(page.getByTestId('desk-mobile-symbol')).toBeVisible();
   for(const period of ['1m','3m','60m']){
     await page.locator(`[data-desk-timeframe-option="${period}"]`).click();
     const chart=page.locator(`[data-desk-chart-code="${code}"][data-desk-chart-timeframe="${period}"]`);
     await expect.poll(async()=>Number(await chart.getAttribute('data-desk-chart-count'))).toBeGreaterThan(0);
     const count=Number(await chart.getAttribute('data-desk-chart-count'));
     if(phase==='after'&&code!=='005930'){
       await expect(page.locator('[data-desk-chart-partial]')).toHaveCount(0);
       await expect(page.locator('[data-desk-chart-close]')).toContainText('시 - · 고 - · 저 - · 종 -');
       const b=(await page.locator('[data-desk-chart-canvas]').boundingBox())!;
       const tip=page.locator('[data-desk-chart-crosshair]');
       let found=false;
       for(let ratio=.9;ratio>.05;ratio-=.03){await page.mouse.move(b.x+b.width*ratio,b.y+100);if((await tip.textContent())?.includes('무거래')){found=true;break;}}
       expect(found).toBe(true); await expect(tip).toContainText('시 -');await expect(tip).toContainText('량 0주');
     }
     await page.screenshot({path:path.join(output,`${phase}-${code}-${period}.png`)});
     results.push({code,name,period,count,inferred:await chart.getAttribute('data-desk-estimated-count'),official:await chart.getAttribute('data-desk-official-count'),tooltip:await page.locator('[data-desk-chart-crosshair]').textContent()});
   }
 }
 writeFileSync(path.join(output,phase+'-results.json'),JSON.stringify({input:'deterministic synthetic provider completion, identity labels only; no live price claim',results},null,2));
});
