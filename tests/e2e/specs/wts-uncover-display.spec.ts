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
 await setup(page,{open:true,skipped:{A000660:'bus_quote_absent',A005930:'bus_read_failed'}});
 await page.goto(gateway+'/trading/markets');
 const note=page.locator('[data-desk-spark-note]');
 await expect(note).toBeVisible({timeout:30_000});
 // 이미 곡선(3점)이 있는 종목의 서버 실패도 가려지지 않고, 정상일 수 있는 무체결은 장애 문구가 아니다.
 await expect(note).toContainText('005930 수신 끊김 · 마지막 기록 09:32 (시세 버스 조회 실패)');
 await expect(note).toContainText('000660 새 체결 대기 · 마지막 기록 없음');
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
