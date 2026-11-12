/** Page-two supplier rejection: received weekly rows, stable reason and actual retry. */
import { test, expect } from "../support/n13-offline";
import { mkdirSync, writeFileSync } from "node:fs";
import path from "node:path";
const boundary = Date.parse("2026-09-09T14:10:00Z") / 1000;
test.use({video:"off",trace:"off",launchOptions:{executablePath:process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH}});
test("weekly page-two rejection retains 500 rows and stable reason, retry fills 501", async ({page}) => {
  test.setTimeout(120000);
  await page.clock.install({time:new Date(boundary*1000)});
  const calls: {period:string;at:number;count:number}[]=[];
  let weeklyReads=0;
  await page.route("**/api/markets/overseas/candles/*",async route=>{
    const period=new URL(route.request().url()).searchParams.get("period")??"D";
    const failed=period==="W" && ++weeklyReads<3;
    const n=period==="W"?(failed?500:501):2;
    const rows=Array.from({length:n},(_,i)=>({ts:boundary-86400-(n-i)*7*86400,ts_end:boundary-86400-(n-i-1)*7*86400,
      o:100,h:102,l:99,c:101,v:0,session:"regular",finality:"final",trading_date:"2026-09-08"}));
    calls.push({period,at:await page.evaluate(()=>Date.now()),count:n});
    return route.fulfill({json:{symbol:"AAPL",exchange:"NAS",period,source:"page2-synthetic",timezone:"America/New_York",
      session:"regular",session_exact:true,bar_labeling:"interval_start",candles:rows,count:n,total_count:n,
      truncated:failed,truncated_reason:failed?"provider_query_failed: g3204/W HTTP 500 IGW00201":"",
      stale:false,error:"",current_bar_state:"not_expected",live_leg_outcome:"bars",desk_chart:null,
      cache:{expires_at:boundary+600,client_ttl_sec:600}}});
  });
  await page.goto(process.env.WEB_GATEWAY_URL!+"/trading/markets/overseas-stock");
  await page.locator('[data-desk-timeframe-option="W"]').click();
  const chart=page.locator('[data-desk-chart-code="AAPL"][data-desk-chart-timeframe="W"]');
  const notice=chart.locator('[data-desk-provider-failure]');
  await expect(chart).toHaveAttribute("data-desk-chart-count","500");
  await expect(notice).toHaveText("일부만 받음 · 공급자 요청 제한 · 다시 받는 중");
  await page.clock.pauseAt(await page.evaluate(()=>Date.now()+100));
  await notice.evaluate(node=>{
    const samples=[node.textContent];(window as any).__page2Notices=samples;
    new MutationObserver(()=>{if(node.textContent!==samples.at(-1))samples.push(node.textContent);})
      .observe(node,{subtree:true,childList:true,characterData:true});
  });
  await page.clock.runFor(5100);
  await expect.poll(()=>weeklyReads).toBe(2);
  await expect(chart).toHaveAttribute("data-desk-chart-count","500");
  await expect(notice).toHaveText("일부만 받음 · 공급자 요청 제한 · 다시 받는 중");
  expect(await page.evaluate(()=>(window as any).__page2Notices)).toHaveLength(1);
  const output=process.env.N13_ARTIFACT_DIR!;mkdirSync(output,{recursive:true});
  await page.screenshot({path:path.join(output,"weekly-partial.png")});
  await page.clock.runFor(15100);
  await expect.poll(()=>weeklyReads).toBe(3);
  await expect(chart).toHaveAttribute("data-desk-chart-count","501");
  await expect(notice).toHaveCount(0);
  await expect(page.getByText(/일부만 받음|앞 구간 일부/)).toHaveCount(0);
  await page.screenshot({path:path.join(output,"weekly-recovered.png")});
  writeFileSync(path.join(output,"weekly-recovery.json"),JSON.stringify({calls,weeklyReads,count:501},null,2));
});
