/** LIVE4: existing offline transport; fixed before/candidate sources, no live API. */
import { test, expect } from '../support/n13-offline';
import { installIndicesFixture, krRow } from '../support/n13-u9-fixture';
import { mkdirSync, writeFileSync } from 'node:fs';
import path from 'node:path';
const before = process.env.LIVE4_BASELINE === '1';
const output = process.env.N13_ARTIFACT_DIR!;
const base = process.env.WEB_GATEWAY_URL!;
test.use({ serviceWorkers:'block', trace:'off', video:'off' });
for (const theme of ['light','dark']) test(`LIVE4 data ${theme}`, async ({page,isMobile}) => {
 test.setTimeout(120000);
 await page.setViewportSize(isMobile ? {width:390,height:844} : {width:1440,height:900});
 await page.clock.setFixedTime(new Date('2026-10-27T00:00:00Z'));
 await page.addInitScript(t => localStorage.setItem('ds-theme',t),theme);
 const errors:string[]=[];page.on('pageerror',e=>errors.push(e.message));
 await installIndicesFixture(page);
 await page.route('**/api/domestic-stock/quote/inquire-daily-indexchartprice*',async route=>{
  const code=new URL(route.request().url()).searchParams.get('FID_INPUT_ISCD')??'0001';
  const missing=new Set(['20231027','20231103','20241101','20241108','20251107']);
  const rows=Array.from({length:157},(_,i)=>krRow(code,'153000',new Date(Date.UTC(2026,9,23-i*7)).toISOString().slice(0,10).replaceAll('-',''))).filter(row=>!before||!missing.has(row.stck_bsop_date));
  await route.fulfill({status:200,contentType:'application/json',body:JSON.stringify({status:'success',data:{output2:rows,cache_verified:true,cache_health:before?'provider_not_provided':'healthy',history_partial:false,freshness:before?'stale':'fresh',data_as_of:'20261023',expected_data_as_of:before?'20261026':'20261023'}})});
 });
 await page.goto(base+'/trading/markets/indices',{waitUntil:'networkidle'});
 await page.getByRole('button',{name:'주',exact:true}).click();
 const series=page.locator('.ds-indices-chart [data-series-key="major:kospi"]');
 await expect(series).toHaveCount(before?0:1);
 if(!before) await expect(page.getByTestId('indices-data-state')).not.toContainText('조회 실패');
 mkdirSync(output,{recursive:true});
 const name=`${before?'before':'after'}-${isMobile?'M':'D'}-${theme}`;
 await page.screenshot({path:path.join(output,name+'-indices-W.png')});
 await page.route('**/api/markets/realtime/daily-candles/*',async route=>{
  const candles=Array.from({length:300},(_,i)=>({ts:Date.UTC(2025,11,31+i)/1000,o:70000+i*10,h:71500+i*10,l:69000+i*10,c:71000+i*10,v:1000000,unsettled:!before&&i===299}));
  await route.fulfill({status:200,contentType:'application/json',body:JSON.stringify({source:'history-cache:KIS',venue:'krx',period:'D',candles,error:'',empty_reason:''})});
 });
 await page.goto(base+'/trading/markets',{waitUntil:'domcontentloaded'});
 if(isMobile) await page.locator('button[data-desk-symbol]').first().click();
 await page.getByRole(isMobile?'tab':'button',{name:'정규장',exact:true}).click();
 await expect(page.locator('[data-desk-chart-count="300"]')).toBeAttached();
 // b3edefe7 removed internal verification badges; received values remain visible.
 await expect(page.locator('[data-desk-kr-provisional]')).toHaveCount(0);
 await expect(page.locator('[data-desk-chart-count="300"]')).toHaveAttribute('data-desk-chart-latest',String(Date.UTC(2025,11,31+299)/1000));
 await expect(page.locator('html')).toHaveAttribute('data-theme',theme);
 await page.screenshot({path:path.join(output,name+'-kr-D.png')});
 writeFileSync(path.join(output,name+'.json'),JSON.stringify({errors,viewport:page.viewportSize(),body:await page.locator('body').innerText(),overflow:await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth)},null,2));
 expect(errors).toEqual([]);
});
