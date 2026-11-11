/** U9 actual candidate UI: numeric epochs, separate stored dates, rejection and
 * selection generations. Existing n13 offline transport/source proof owns builds.
 * SW-P14 retains the last trading day's curve and consumes native US Y. */
import { mkdirSync } from "node:fs";
import path from "node:path";
import { expect, test } from "../support/n13-offline";
import { installIndicesFixture, DAILY } from "../support/n13-u9-fixture";
const gateway=process.env.WEB_GATEWAY_URL??"http://127.0.0.1:18080";
const artifacts=process.env.N13_ARTIFACT_DIR??"/tmp/n13-step1-artifacts";
for (const flavor of ["trading","watch-live"]) for (const theme of ["light","dark"]) {
 test(`U9 ${flavor} ${theme} actual stored timeline and axes`,async({page},info)=>{
  const errors:string[]=[];page.on("pageerror",e=>errors.push(e.message));
  await page.clock.setFixedTime(new Date("2026-09-07T03:00:00Z"));
  await page.addInitScript(theme=>localStorage.setItem("ds-theme",theme),theme);
  const requests=await installIndicesFixture(page);
  await page.goto(`${gateway}/${flavor}/markets/indices`,{waitUntil:"networkidle"});
  await expect(page.locator("html")).toHaveAttribute("data-theme",theme);
  const state=page.getByTestId("indices-data-state"),chart=page.locator(".ds-indices-chart");
  await expect(page.getByText("기준일 시세",{exact:true})).toBeVisible();
  await expect(chart.locator("[data-series-key]")).toHaveCount(2);
  await expect(chart.locator('[data-series-key="major:kospi"]')).toHaveAttribute("data-series-last-time",String(DAILY+15*3600+30*60-9*3600));
  await page.getByRole("button",{name:"월",exact:true}).click();
  const kospi=chart.locator('[data-series-key="major:kospi"]'),kosdaq=chart.locator('[data-series-key="major:kosdaq"]');
  await expect(kospi).toHaveAttribute("data-price-scale","right");await expect(kosdaq).toHaveAttribute("data-price-scale","left");
  await page.getByRole("button",{name:"S&P 500 비교선 추가",exact:true}).click();
  const spx=chart.locator('[data-series-key="major:spx"]');
  await expect(spx).toHaveAttribute("data-price-scale","overlay:major:spx");
  await page.getByRole("button",{name:/^KOSDAQ 코스닥 종합/}).click();
  await expect(kosdaq).toHaveAttribute("data-price-scale","right");await expect(kospi).toHaveAttribute("data-price-scale","left");
  expect(await chart.getAttribute("data-right-axis-color")).toBe(await kosdaq.getAttribute("data-series-color"));
  await expect(kosdaq).toHaveAttribute("data-series-last-time",String(Date.parse("2026-08-03T00:00:00Z")/1000));
  await expect(state).toContainText("마지막 조회");
  const capture=path.join(artifacts,"u9-captures");mkdirSync(capture,{recursive:true});
  await page.screenshot({path:path.join(capture,`${info.project.name}-${flavor}-${theme}-stored.png`),fullPage:true});
  await page.getByRole("button",{name:/^S&P 500 미국 대형주/}).click();
  await page.getByRole("button",{name:"년",exact:true}).click();
  await expect(spx).toHaveAttribute("data-series-last-time",String(DAILY));
  expect(requests.some(r=>r.includes("index-series/SPX")&&r.includes("timeframe=1y"))).toBe(true);
  await page.getByRole("button",{name:"당일",exact:true}).click();
  await expect(page.getByText("기준일 시세",{exact:true})).toBeVisible();
  await expect(spx).toHaveAttribute("data-series-last-time",String(Date.parse("2026-09-03T13:45:00Z")/1000));
  expect(requests.filter(r=>r.includes("index-series/SPX")&&r.includes("timeframe=1mo")).length).toBe(1);
  expect(errors).toEqual([]);
 });
}
for(const scenario of ["one","empty","conflict","invalid"] as const) {
 test(`U9 actual ${scenario} retains quote and original timestamp`,async({page})=>{
  const errors:string[]=[];page.on("pageerror",e=>errors.push(e.message));
  await installIndicesFixture(page,{scenario});
  await page.goto(`${gateway}/trading/markets/indices`,{waitUntil:"networkidle"});
  // Quote and chart validity are independent; corrupt series cannot erase the quote.
  await expect(page.getByRole("button",{name:/^KOSPI 코스피 종합/})).toContainText("3,333.00");
  await expect(page.locator('.ds-indices-chart [data-series-key]')).toHaveCount(scenario==="one"?2:0);
  expect(errors).toEqual([]);
 });
}
for(const dailyError of [false,true]) test(`U9 late D ${dailyError?"error":"success"} cannot overwrite M`,async({page})=>{
 let release!:()=>void;const pending=new Promise<void>(resolve=>release=resolve);
 const requests=await installIndicesFixture(page,{delayDaily:()=>pending,dailyError});
 await page.goto(`${gateway}/trading/markets/indices`,{waitUntil:"networkidle"});
 const started=page.waitForRequest(r=>r.url().includes("FID_PERIOD_DIV_CODE=D"));
 await page.getByRole("button",{name:"일",exact:true}).click();
 await started;
 // Observe the original pending request before switching generation.
 await page.getByRole("button",{name:"월",exact:true}).click();
 const row=page.locator('.ds-indices-chart [data-series-key="major:kospi"]');
 await expect(row).toHaveAttribute("data-series-last-time",String(Date.parse("2026-08-03T00:00:00Z")/1000));
 release();await expect.poll(()=>requests.some(r=>r.includes("FID_PERIOD_DIV_CODE=D"))).toBeTruthy();
 await page.waitForTimeout(100);
 await expect(row).toHaveAttribute("data-series-last-time",String(Date.parse("2026-08-03T00:00:00Z")/1000));
 await expect(page.getByTestId("indices-data-state")).not.toContainText("실패");
});

test("U9 actual desk RS consumes the numeric index timeline",async({page,isMobile},info)=>{
 await installIndicesFixture(page);
 await page.route("**/api/markets/realtime/daily-candles/*",async route=>{
  const candles=[DAILY-86400,DAILY].map((ts,i)=>({ts,o:80000,h:82000,l:79000,c:80000+i*1000,v:100,unsettled:false}));
  await route.fulfill({status:200,contentType:"application/json",body:JSON.stringify({symbol:"005930",period:"D",candles,source:"candle-store"})});
 });
 await page.goto(`${gateway}/trading/markets`,{waitUntil:"domcontentloaded"});
 if(isMobile) await page.locator("button[data-desk-symbol]").first().click();
 await page.getByRole("button",{name:"일봉",exact:true}).click();
 const chart=page.locator("[data-desk-rs-points]:visible");
 await expect(chart).toHaveAttribute("data-desk-rs-points","2");
 await expect(chart).toHaveAttribute("data-desk-rs-note","");
 const toggle=page.locator('[data-desk-indicator="rs"]:visible');
 if(await toggle.getAttribute("aria-pressed")==="false") await toggle.click();
 await expect(toggle).toHaveAttribute("aria-pressed","true");
 const capture=path.join(artifacts,"u9-captures");mkdirSync(capture,{recursive:true});
 await chart.scrollIntoViewIfNeeded();
 await chart.screenshot({path:path.join(capture,`${info.project.name}-rs-visible-chart.png`)});
 await page.screenshot({path:path.join(capture,`${info.project.name}-rs.png`),fullPage:true});
});

test("U9 visual absence one and error captures",async({page},info)=>{
 test.setTimeout(120_000);
 const capture=path.join(artifacts,"u9-captures");mkdirSync(capture,{recursive:true});
 for(const theme of ["light","dark"]) for(const scenario of ["normal","one","empty","conflict","invalid"] as const){
  await page.unroute("**/api/**");
  await page.addInitScript(theme=>localStorage.setItem("ds-theme",theme),theme);
  await installIndicesFixture(page,{scenario});
  await page.goto(`${gateway}/trading/markets/indices`,{waitUntil:"networkidle"});
  const state=page.getByTestId("indices-data-state");
  await expect(page.getByText(scenario==="normal"||scenario==="one"?"기준일 시세":"당일 데이터 없음",{exact:true})).toBeVisible();
  await state.scrollIntoViewIfNeeded();
  await page.screenshot({path:path.join(capture,`${info.project.name}-${theme}-${scenario}.png`),fullPage:true});
 }
});

test("B14 B15 closed daily indices retain supplied values and original dates", async ({page},info) => {
  await page.clock.setFixedTime(new Date("2026-09-07T03:00:00Z"));
  await installIndicesFixture(page);
  await page.route("**/api/domestic-stock/quote/inquire-daily-indexchartprice?**", async route => {
    const code = new URL(route.request().url()).searchParams.get("FID_INPUT_ISCD");
    const price = code === "1001" ? 850 : 3200;
    await route.fulfill({json:{status:"success",data:{output2:[],display_bars:[
      {stck_bsop_date:"20260903",bstp_nmix_prpr:price,bstp_nmix_oprc:price,bstp_nmix_hgpr:price,bstp_nmix_lwpr:price,acml_vol:10},
      {stck_bsop_date:"20260902",bstp_nmix_prpr:price-1,bstp_nmix_oprc:price-1,bstp_nmix_hgpr:price-1,bstp_nmix_lwpr:price-1,acml_vol:10},
    ],freshness:"stale",stale:true,cache_verified:false,data_as_of:"20260903",stale_reason:"provider_unavailable"}}});
  });
  await page.route("**/api/overseas-stock/quote/index-series/**", async route => {
    await route.fulfill({json:{candles:[],display_bars:[
      {ts:DAILY,open:5502,high:5502,low:5502,close:5502,volume:10},
      {ts:DAILY-86400,open:5501,high:5501,low:5501,close:5501,volume:10},
    ],stale:true,cache_verified:false,data_as_of:"20260903",stale_reason:"provider_unavailable"}});
  });
  await page.goto(`${gateway}/trading/markets/indices`,{waitUntil:"networkidle"});
  await page.getByRole("button",{name:"일",exact:true}).click();
  const chart=page.locator(".ds-indices-chart");
  await expect(chart.locator('[data-series-key="major:kospi"]')).toHaveAttribute("data-series-last-time",String(DAILY));
  await expect(page.getByTestId("indices-data-state")).toContainText("마지막 조회");
  await page.getByRole("button",{name:"S&P 500 비교선 추가",exact:true}).click();
  await expect(chart.locator('[data-series-key="major:spx"]')).toHaveAttribute("data-series-last-time",String(DAILY));
  const capture=path.join(artifacts,"closed-index-captures");mkdirSync(capture,{recursive:true});
  await page.screenshot({path:path.join(capture,`${info.project.name}.png`),fullPage:true});
});
