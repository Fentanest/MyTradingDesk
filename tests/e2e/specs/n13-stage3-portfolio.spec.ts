/** U1/U3/U8/U12 exact state/UI boundary. Root issues the candidate; Gemini runs
 * Playwright and reviews captures. Author does not claim unseen visual quality.
 * Inner scroll containers are outside a viewport fullPage capture; record the
 * actual holding row separately without replacing any state or geometry assert. */
import { test,expect } from "../support/n13-offline";
import { stage3At,stage3Page,stage3Projection,stage3ReadRoutes,emptyRef } from "../support/n13-stage3-fixture";
import path from "node:path";
import { readFileSync, writeFileSync } from "node:fs";
const gateway=process.env.WEB_GATEWAY_URL??"http://127.0.0.1:18080";
const envelope=(data:unknown)=>JSON.stringify({status:"success",tr_id:"N13-STAGE3-FIXTURE",warnings:[],data});
test("N13 stage3 native weighted totals compact responsive themes and account selection",async({page,isMobile},info)=>{
 await page.clock.install({time:stage3At});const data=stage3Page();await stage3ReadRoutes(page,data);
 await page.route("**/api/portfolio/projection",r=>{expect(r.request().method()).toBe("POST");const request=r.request().postDataJSON();expect(request.accounts).toHaveLength(2);const response=stage3Projection(data,request.venue_axis);response.projections[0].source="daily_close";response.projections[0].price_date="2026-09-02";return r.fulfill({status:200,contentType:"application/json",body:envelope(response)});});
 await page.goto(`${gateway}/trading/portfolio`,{waitUntil:"domcontentloaded"});await expect(page.getByTestId("portfolio-holding-row")).toHaveCount(1);await page.clock.fastForward(1100);
 const row=page.getByTestId("portfolio-holding-row");await expect(row).toContainText("99.99 USD");await expect(page.getByTestId("portfolio-native-USD")).toContainText("99.99 USD");
 await expect(page.getByTestId("portfolio-automatic-capture")).toContainText("수익률 기록 1/2계좌 · 일부 계좌 기록 미완료");await expect(page.getByTestId("portfolio-automatic-capture")).not.toContainText("조회 실패 0");
 await expect(page.getByRole("textbox",{name:/token/i})).toHaveCount(0);await expect(page.getByText(/data\/secrets|스냅샷 재확인|일별 스냅샷 저장/)).toHaveCount(0);
 const selector=page.getByRole("combobox",{name:"수익률 계좌"});await expect(selector).toHaveValue(emptyRef);await expect(page.getByTestId("portfolio-twr-chart")).toBeVisible();const other=data.valuations[0].account_ref;await selector.selectOption(other);await expect(page.getByTestId("portfolio-twr-empty")).toHaveText("기록 없음");await selector.selectOption(emptyRef);await expect(page.getByTestId("portfolio-twr-chart")).toBeVisible();await expect(selector).toHaveValue(emptyRef);
 // U12's representative fixture has nine fields and at most two text lines.
 // A dated daily close is a normal price source; full timestamp/cost notes are
 // exercised separately below, without imposing a maximum row height.
 await expect(page.getByRole("checkbox",{name:"제세금 반영"})).not.toBeChecked();
 await expect(row.locator("td").nth(4)).toContainText("종가 · 9/2");
 await expect(row.locator("td").nth(6)).toHaveClass(/ds-up/);await expect(row.locator("td").nth(5)).not.toHaveClass(/ds-up|ds-down/);
 const measurements=[];for(const width of isMobile?[390]:[1440,900,600]){await page.setViewportSize({width,height:1000});for(const theme of ["light","dark"]){
  const current=await page.locator("html").getAttribute("data-theme");if(current!==theme){await page.getByRole("button",{name:/라이트|다크|테마/}).first().click();}await expect(page.locator("html")).toHaveAttribute("data-theme",theme);
  await expect.poll(()=>page.evaluate(()=>document.documentElement.scrollWidth<=window.innerWidth+1)).toBe(true);
  await expect(page.locator("body")).not.toContainText("acct_");expect(await page.locator("[aria-label],[title]").evaluateAll(nodes=>nodes.some(n=>/acct_/.test(`${n.getAttribute("aria-label")} ${n.getAttribute("title")}`)))).toBe(false);
  const measure=await row.evaluate(el=>{const rect=el.getBoundingClientRect();const clone=el.closest("table")!.cloneNode(true) as HTMLElement;clone.setAttribute("aria-hidden","true");clone.style.position="absolute";clone.style.left="-10000px";clone.style.width=`${el.closest("table")!.getBoundingClientRect().width}px`;document.body.append(clone);for(const c of clone.querySelectorAll<HTMLElement>("td")){c.style.paddingTop="9px";c.style.paddingBottom="9px";}const old=clone.querySelector("tbody tr")!.getBoundingClientRect().height;clone.remove();return {height:rect.height,baselinePaddingHeight:old,padding:[...el.querySelectorAll("td")].map(td=>[getComputedStyle(td).paddingTop,getComputedStyle(td).paddingBottom]),display:getComputedStyle(el).display,cells:el.querySelectorAll("td").length,textLines:[...el.querySelectorAll("td")].map(td=>{const tops=new Set<number>();const walker=document.createTreeWalker(td,NodeFilter.SHOW_TEXT);while(walker.nextNode()){const range=document.createRange();range.selectNodeContents(walker.currentNode);for(const r of range.getClientRects()){if(r.width&&r.height)tops.add(Math.round(r.top));}}return tops.size;})};});
  measurements.push({width,theme,...measure,reduction:1-measure.height/measure.baselinePaddingHeight});
  writeFileSync(path.join(process.env.N13_ARTIFACT_DIR!,`${info.project.name}-stage3-measurements.json`),JSON.stringify(measurements,null,2));
  if(width>900){expect(measure.textLines.every(lines=>lines<=2)).toBe(true);expect(measure.textLines).toContain(2);expect(measure.padding.every(p=>p[0]==="4px"&&p[1]==="4px")).toBe(true);expect.soft(measure.height).toBeLessThanOrEqual(48);expect.soft(measure.height).toBeLessThanOrEqual(measure.baselinePaddingHeight*0.85);}else{expect(measure.display).toBe("grid");}expect(measure.cells).toBe(9);
  await page.screenshot({path:path.join(process.env.N13_ARTIFACT_DIR!,`${info.project.name}-stage3-${width}-${theme}.png`),fullPage:true});
  const scrollBefore=await row.evaluate(el=>{const positions=[];for(let p=el.parentElement;p;p=p.parentElement){positions.push({top:p.scrollTop,left:p.scrollLeft});}return positions;});
  await row.scrollIntoViewIfNeeded();await expect(row).toBeVisible();await expect(row.locator("td")).toHaveCount(9);
  const visibleRow=await row.evaluate(el=>{const r=el.getBoundingClientRect();const ancestors=[];let intersects=r.bottom>0&&r.top<innerHeight&&r.right>0&&r.left<innerWidth;for(let p=el.parentElement;p;p=p.parentElement){const bounds=p.getBoundingClientRect(),style=getComputedStyle(p);ancestors.push({tag:p.tagName,className:p.className,scrollTop:p.scrollTop,scrollLeft:p.scrollLeft,clientHeight:p.clientHeight,scrollHeight:p.scrollHeight});if(/auto|scroll|hidden|clip/.test(style.overflowY)){intersects=intersects&&r.bottom>bounds.top&&r.top<bounds.bottom;}}return {connected:el.isConnected,cells:el.querySelectorAll("td").length,rect:{x:r.x,y:r.y,width:r.width,height:r.height},viewport:{width:innerWidth,height:innerHeight},intersects,ancestors};});
  expect(visibleRow.connected).toBe(true);expect(visibleRow.intersects).toBe(true);
  const holdingFile=`${info.project.name}-stage3-${width}-${theme}-holding.png`;
  await row.screenshot({path:path.join(process.env.N13_ARTIFACT_DIR!,holdingFile)});
  Object.assign(measurements[measurements.length-1],{holdingCapture:{file:holdingFile,...visibleRow},scrollBefore});
  await row.evaluate((el,positions)=>{let i=0;for(let p=el.parentElement;p;p=p.parentElement){const old=positions[i++];p.scrollTop=old.top;p.scrollLeft=old.left;}},scrollBefore);
 }}writeFileSync(path.join(process.env.N13_ARTIFACT_DIR!,`${info.project.name}-stage3-measurements.json`),JSON.stringify(measurements,null,2));
});
// Full provenance/time and cost information may occupy three or more lines.
// It must remain unclipped; U12's quantitative limit belongs to the fixture above.
test("N13 stage3 multiline provenance time and costs remain unclipped",async({page,isMobile},info)=>{
 await page.setViewportSize({width:isMobile?390:1440,height:1000});
 await page.clock.install({time:stage3At});const data=stage3Page();await stage3ReadRoutes(page,data);
 await page.route("**/api/portfolio/projection",r=>r.fulfill({status:200,contentType:"application/json",body:envelope(stage3Projection(data,r.request().postDataJSON().venue_axis))}));
 await page.goto(`${gateway}/trading/portfolio`,{waitUntil:"domcontentloaded"});
 const row=page.getByTestId("portfolio-holding-row");await expect(row).toHaveCount(1);
 await page.getByRole("checkbox",{name:"제세금 반영"}).check();await page.clock.fastForward(1100);
 await expect(row.locator("td").nth(9)).toContainText("-0.01%");await expect(row.locator("td").nth(9)).toHaveClass(/ds-down/);await expect(row.locator("td").nth(7)).toContainText("USD");await expect(row.locator("td").nth(6)).toHaveClass(/ds-up/);await expect(row.locator("td").nth(5)).not.toHaveClass(/ds-up|ds-down/);
 await expect(row.locator("td").nth(4)).toContainText("마지막 체결");await expect(row.locator("td").nth(4)).toContainText("KST");
 // A td can fit while its nested provenance/cost note hides a whole line.
 const measureRow=(el:HTMLElement)=>({height:el.getBoundingClientRect().height,cells:[...el.querySelectorAll("td")].map(td=>{
  const containers=[td,...td.querySelectorAll<HTMLElement>("*")].filter(node=>node===td||node.clientHeight>0&&node.clientWidth>0);
  return containers.map(node=>{
   const bounds=node.getBoundingClientRect(),style=getComputedStyle(node);
   const checkY=node===td||style.overflowY!=="visible",checkX=node===td||style.overflowX!=="visible";
   const walker=document.createTreeWalker(node,NodeFilter.SHOW_TEXT);let textInside=true;
   while(walker.nextNode()){
    const range=document.createRange();range.selectNodeContents(walker.currentNode);
    for(const r of range.getClientRects())if(r.width&&r.height){
     textInside&&=(!checkY||r.top>=bounds.top-1&&r.bottom<=bounds.bottom+1)&&(!checkX||r.left>=bounds.left-1&&r.right<=bounds.right+1);
    }
   }
   return {tag:node.tagName,textInside,clientHeight:node.clientHeight,scrollHeight:node.scrollHeight,clientWidth:node.clientWidth,scrollWidth:node.scrollWidth};
  });
 })});
 const isUnclipped=(measure:ReturnType<typeof measureRow>)=>measure.cells.flat().every(c=>c.textInside&&c.scrollHeight<=c.clientHeight+1&&c.scrollWidth<=c.clientWidth+1);
 const measurements=[];
 for(const theme of ["light","dark"]){
  if(await page.locator("html").getAttribute("data-theme")!==theme)await page.getByRole("button",{name:/라이트|다크|테마/}).first().click();
  await expect(page.locator("html")).toHaveAttribute("data-theme",theme);
  await row.scrollIntoViewIfNeeded();await expect(row.locator("td")).toHaveCount(10);
  const measure=await row.evaluate(measureRow);
  measurements.push({theme,...measure});
  writeFileSync(path.join(process.env.N13_ARTIFACT_DIR!,`${info.project.name}-stage3-multiline-measurements.json`),JSON.stringify(measurements,null,2));
  expect(isUnclipped(measure)).toBe(true);
  await row.screenshot({path:path.join(process.env.N13_ARTIFACT_DIR!,`${info.project.name}-stage3-multiline-${theme}.png`)});
  // One discriminator: DOM text and td geometry still pass when KST is hidden.
  if(!isMobile&&theme==="light"){
   const note=row.locator("td").nth(4).locator("small"),originalStyle=await note.getAttribute("style");
   try{
    await note.evaluate(el=>{el.style.maxHeight="16px";el.style.overflow="hidden";});
    const clipped=await row.evaluate(measureRow);
    writeFileSync(path.join(process.env.N13_ARTIFACT_DIR!,"discrimination-probe.json"),JSON.stringify({normal:measure,clipped,normalUnclipped:isUnclipped(measure),clippedUnclipped:isUnclipped(clipped)},null,2));
    await expect(note).toContainText("KST");
    const clippedNote=clipped.cells[4].find(c=>c.tag==="SMALL")!;
    expect(clippedNote.clientHeight).toBe(16);expect(clippedNote.scrollHeight).toBeGreaterThan(clippedNote.clientHeight);
    expect(clippedNote.textInside).toBe(false);expect(isUnclipped(clipped)).toBe(false);
   }finally{
    await note.evaluate((el,style)=>{if(style===null)el.removeAttribute("style");else el.setAttribute("style",style);},originalStyle);
   }
  }
 }
});
test("N13 stage3 partial metrics long text and late projection success error",async({page,isMobile},info)=>{
 await page.clock.install({time:stage3At});const data=stage3Page();data.holdings[0].name="긴 종목 이름과 데이터 확인 안내 ".repeat(8);await stage3ReadRoutes(page,data);
 let entered=0,released=0,held=false,lateStatus=200;let release=()=>{};let gate=Promise.resolve();
 await page.route("**/api/portfolio/projection",async r=>{const request=r.request().postDataJSON(),delay=held;if(delay){entered++;await gate;}const out=stage3Projection(data,request.venue_axis);if(delay){out.projections[0].projection_price="999999";out.projections[0].native.evaluation_amount.amount="999999";out.native_currency_totals[1].evaluation_amount.amount="999999";}await r.fulfill({status:delay?lateStatus:200,contentType:"application/json",body:delay&&lateStatus!==200?JSON.stringify({message:"late failure sentinel"}):envelope(out)}).catch(e=>{if(!/closed|handled|abort|cancel/i.test(String(e)))throw e;});if(delay)released++;});
 await page.goto(`${gateway}/trading/portfolio`,{waitUntil:"domcontentloaded"});await expect(page.getByTestId("portfolio-holding-row")).toHaveCount(1);await page.clock.fastForward(1100);
 for(const status of [200,503]){lateStatus=status;held=true;gate=new Promise<void>(r=>{release=r;});const before=entered;await page.clock.fastForward(60_100);await expect.poll(()=>entered).toBeGreaterThan(before);held=false;await page.getByLabel("국내 시세 기준").selectOption("J");const previous=released;release();await expect.poll(()=>released).toBeGreaterThan(previous);await expect(page.getByTestId("portfolio-native-USD")).toContainText("99.99 USD");await expect(page.locator("body")).not.toContainText("999,999");await expect(page.locator("body")).not.toContainText("late failure sentinel");await page.getByLabel("국내 시세 기준").selectOption("UN");}
 await page.route("**/api/portfolio/projection",r=>{const out=stage3Projection(data);out.projections[0].status="unavailable";out.projections[0].reason="component_unavailable";out.projections[0].projected_after_cost_return_pct=null;out.projections[0].liquidation_cost={amount:null,status:"unavailable",as_of:null,basis:"component_unavailable"};out.native_currency_totals[1].projected_after_cost_return_pct={value_pct:null,status:"unavailable",as_of:null,basis:"component_unavailable"};out.account_valuations[0].native_currency_totals=out.native_currency_totals;return r.fulfill({status:200,contentType:"application/json",body:envelope(out)});});
 await page.clock.fastForward(60_100);await page.getByRole("checkbox",{name:"제세금 반영"}).check();const row=page.getByTestId("portfolio-holding-row");await expect(row.locator("td").nth(9)).toContainText("—");await expect(row.locator("td").nth(7)).toContainText("미확정");await expect(row.locator("td").nth(5)).toContainText("99.99 USD");
 await page.addStyleTag({content:"html{font-size:20px} [data-testid=portfolio-holding-row] td{font-size:18px;line-height:1.6}"});await expect.poll(()=>page.evaluate(()=>document.documentElement.scrollWidth<=window.innerWidth+1)).toBe(true);expect(await row.evaluate(el=>[...el.querySelectorAll("td")].every(td=>td.scrollHeight<=td.clientHeight+1))).toBe(true);
 await page.screenshot({path:path.join(process.env.N13_ARTIFACT_DIR!,`${info.project.name}-stage3-partial-long.png`),fullPage:true});
});

// COST-FIX: one synthetic interaction covers the three cost states and toggle
// cache invalidation; the offline fixture denies all non-owned mutations.
test("COST-FIX failure retry partial and complete costs with toggle cache", async ({page}, info) => {
  await page.clock.install({time: stage3At});
  const data = stage3Page();
  data.holdings.push({...structuredClone(data.holdings[0]), symbol: "MSFT", name: "합성 비용 미확정 종목"});
  data.valuations[0].holding_count = 2;
  await stage3ReadRoutes(page, data);
  let mode: "failure" | "partial" | "complete" = "failure";
  let requests = 0;
  await page.route("**/api/portfolio/projection", async route => {
    requests++;
    if (mode === "failure") return route.fulfill({status:503,contentType:"application/json",body:JSON.stringify({message:"합성 비용 서버 일시 오류"})});
    const response = stage3Projection(data, route.request().postDataJSON().venue_axis);
    response.recalc_identity = requests.toString(16).padStart(64, "0");
    response.next_revaluation_at = null;
    const second = structuredClone(response.projections[0]);
    second.symbol = "MSFT";
    if (mode === "partial") {
      second.status = "unavailable";
      second.reason = "price_time_unknown";
      second.projected_after_cost_return_pct = null;
      second.liquidation_cost = {amount:null,status:"unavailable",as_of:null,basis:"component_unavailable"};
      const total = response.native_currency_totals[1];
      total.projected_liquidation_cost = {amount:null,status:"partial",as_of:null,basis:"liquidation_cost"};
      total.projected_after_cost_return_pct = {value_pct:null,status:"partial",as_of:null,basis:"liquidation_cost"};
    }
    response.projections.push(second);
    response.account_valuations[0].native_currency_totals = response.native_currency_totals;
    return route.fulfill({status:200,contentType:"application/json",body:envelope(response)});
  });
  await page.goto(`${gateway}/trading/portfolio`, {waitUntil:"domcontentloaded"});
  const toggle = page.getByRole("checkbox", {name:"제세금 반영"});
  await toggle.check();
  await page.clock.fastForward(1100);
  await expect(page.getByTestId("portfolio-cost-error")).toContainText("평가 갱신 실패");
  await expect(page.getByTestId("portfolio-cost-error")).not.toContainText("합성 비용 서버 일시 오류");
  await expect(page.getByRole("button", {name:"다시 계산"})).toHaveClass(/ds-btn--utility/);
  await expect(page.getByTestId("portfolio-return-basis")).toContainText("계산 실패");
  const section = page.getByTestId("portfolio-return-basis").locator("..");
  await section.scrollIntoViewIfNeeded();
  await page.screenshot({path:path.join(process.env.N13_ARTIFACT_DIR!, `${info.project.name}-cost-failure.png`)});
  mode = "partial";
  await page.getByRole("button", {name:"다시 계산"}).click();
  await page.clock.fastForward(1100);
  await expect(page.getByTestId("portfolio-cost-error")).toHaveCount(0);
  await expect(page.getByTestId("portfolio-cost-unresolved")).toContainText("1종목 비용 미확정");
  await expect(page.getByTestId("portfolio-cost-unresolved")).toContainText("MSFT");
  await expect(page.getByTestId("portfolio-cost-unresolved")).toContainText("시세 시각 조회 실패");
  const rows = page.getByTestId("portfolio-holding-row");
  await expect(rows.first().locator("td").nth(9)).toContainText("-0.01%");
  await expect(rows.nth(1).locator("td").nth(9)).toContainText("—");
  await expect(rows.nth(1).locator("td").nth(7)).toContainText("미확정");
  await expect(page.getByTestId("portfolio-native-USD").locator("dl div").last()).toContainText("—");
  await expect(page.getByTestId("portfolio-native-USD")).toContainText("일부 미확정");
  await expect(page.locator("body")).not.toContainText(/1센트|보수적|가정 청산/);
  await page.getByTestId("portfolio-cost-unresolved").scrollIntoViewIfNeeded();
  await page.screenshot({path:path.join(process.env.N13_ARTIFACT_DIR!, `${info.project.name}-cost-partial.png`)});
  await rows.first().screenshot({path:path.join(process.env.N13_ARTIFACT_DIR!, `${info.project.name}-cost-confirmed-row.png`)});
  await toggle.uncheck();
  await expect(page.getByRole("columnheader", {name:"제세금"})).toHaveCount(0);
  await page.clock.fastForward(1100);
  await expect(page.getByTestId("portfolio-cost-unresolved")).toHaveCount(0);
  await expect(rows.nth(1).locator("td")).toHaveCount(9);
  await expect(page.getByTestId("portfolio-return-basis")).toContainText("수익률 세전");
  mode = "complete";
  const before = requests;
  await toggle.check();
  await page.clock.fastForward(1100);
  await expect.poll(() => requests).toBeGreaterThan(before);
  await expect(page.getByTestId("portfolio-return-basis")).toContainText("제세금 반영 · 계산");
  await expect(page.getByTestId("portfolio-return-basis")).toContainText("KST");
  await expect(page.getByTestId("portfolio-cost-unresolved")).toHaveCount(0);
  await expect(rows.nth(1).locator("td").nth(9)).toContainText("-0.01%");
  await page.reload({waitUntil:"domcontentloaded"});
  await expect(toggle).toBeChecked();
  await page.clock.fastForward(1100);
  await expect(page.getByTestId("portfolio-return-basis")).toContainText("제세금 반영 · 계산");
  await page.getByTestId("portfolio-return-basis").scrollIntoViewIfNeeded();
  await page.screenshot({path:path.join(process.env.N13_ARTIFACT_DIR!, `${info.project.name}-cost-complete.png`)});
  expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1)).toBe(true);
});

// Rows come from the Go handler test log, so the browser never reimplements badges.
test("COST-FIX-F1 settings resolver badges", async ({page}, info) => {
  test.skip(!process.env.COST_FIX_SETTINGS_ROWS, "환경상 미실행: COST_FIX_SETTINGS_ROWS의 producer rows 파일 필요");
  // BoardShell scrolls internally; give every settings row a visible viewport.
  await page.setViewportSize({width: 1600, height: 3300});
  const rows = JSON.parse(readFileSync(process.env.COST_FIX_SETTINGS_ROWS!, "utf8"));
  await stage3ReadRoutes(page, stage3Page());
  await page.route("**/api/portfolio/pricing/settings*", route => route.fulfill({
    status: 200, contentType: "application/json", body: envelope({
      schema_version: 1, accounts: [], selected_account_ref: "", pricing_profile: null,
      runtime_policy: {broker_projection_ttl_seconds:30,quote_stale_seconds:10,quote_future_skew_seconds:5,projection_throttle_ms:1000},
      pricing_revision: "cost-fix-f1", writes_locked: false, warnings: [], rows,
    }),
  }));
  await page.goto(`${gateway}/trading/settings`, {waitUntil:"domcontentloaded"});
  await expect(page.getByTestId("pricing-settings-panel")).toBeVisible();
  for (const id of ["us.finra.taf", "us.finra.taf.pause-2026", "us.finra.taf.resume-2027"]) {
    const row = page.getByTestId(`pricing-row-${id}`);
    await expect(row).toContainText("부과 없음");
    await expect(row.locator("td").nth(2)).toHaveText("미적용");
  }
  for (const id of ["kis.kr.etf.krx", "kiwoom.kr.etn.krx"]) { // SW-P22: KIS/Kiwoom ETF/ETN commission counted, tax type unknown
    await expect(page.getByTestId(`pricing-row-${id}`)).toContainText("수수료 계산 · 과세 유형 미확인");
  }
  for (const id of ["kr.etf.transaction_tax", "kr.etn.transaction_tax"]) {
    await expect(page.getByTestId(`pricing-row-${id}`)).toContainText("ETF·ETN 과세 미확인");
  }
  await expect(page.getByTestId("pricing-row-kis.kr.stock.krx")).toContainText("계산에 사용"); // SW-P22-F2: unspecified KIS type applies the BanKIS default
  await expect(page.getByTestId("pricing-row-kis.us.stock")).toContainText("계산에 사용");
  await page.getByTestId("pricing-settings-panel").screenshot({path:path.join(process.env.N13_ARTIFACT_DIR!, `${info.project.name}-cost-settings.png`)});
});

// SW-P5-F4: real page/effects, synthetic data only. Projection is supplied in
// browser memory before fetch dispatch, so this read-only capture sends zero
// non-GET requests (the projection race is exercised by the Node regression).
test("SW-P5-F4 retained single record independent reads and short titles", async ({page, isMobile}, info) => {
  await page.setViewportSize({width: isMobile ? 390 : 1440, height: 900});
  await page.clock.install({time: stage3At});
  const data = stage3Page();
  const chosen = data.valuations[0].account_ref;
  data.twr = [{...data.twr[0], broker: data.valuations[0].broker, account_ref: chosen, points: [data.twr[0].points[0]]}];
  for (const total of data.native_currency_totals) total.cash_amount.basis = "kis_frcr_dncl_amt1";
  for (const account of data.valuations) for (const total of account.native_currency_totals) total.cash_amount.basis = "kis_frcr_dncl_amt1";
  const projection = stage3Projection(data);
  await page.addInitScript(response => {
    const original = window.fetch;
    window.fetch = (input, init) => {
      const url = typeof input === "string" ? input : input instanceof URL ? input.href : input.url;
      if (new URL(url, location.href).pathname === "/api/portfolio/projection") {
        return Promise.resolve(new Response(JSON.stringify({status:"success",data:response}), {status:200,headers:{"content-type":"application/json"}}));
      }
      return original(input, init);
    };
  }, projection);
  await stage3ReadRoutes(page, data);
  let failing = false, publicReads = 0;
  const failed = structuredClone(data);
  failed.valuations = failed.valuations.slice(1); failed.holdings = []; failed.twr = []; failed.twr_status = "read_failed";
  await page.route("**/api/portfolio/overview", route => route.fulfill({status:200,contentType:"application/json",body:envelope(failing ? failed : data)}));
  await page.route("**/api/portfolio/public-performance", route => {
    publicReads++;
    return route.fulfill({status:200,contentType:"application/json",body:JSON.stringify({schema_version:2,status:"insufficient_data",as_of_date:"2026-09-01",curve:[{date:"2026-09-01",cumulative_return_pct:0}],period_returns_pct:{one_day:null,one_month:null,ytd:null,all:0}})});
  });
  const nonGet: string[] = [];
  page.on("request", request => { if (request.method() !== "GET") nonGet.push(`${request.method()} ${new URL(request.url()).pathname}`); });
  await page.goto(`${gateway}/trading/portfolio`, {waitUntil:"domcontentloaded"});
  const selector = page.getByLabel("수익률 계좌");
  await expect(selector).toHaveValue(chosen);
  await expect(page.getByTestId("portfolio-twr-empty")).toContainText("2026-09-01 · 0.00%");
  await expect(page.locator('[title="외화 예수금"]').first()).toBeAttached();
  await expect(page.getByTestId("portfolio-holding-row")).toHaveCount(1);
  const capture = async (state: string) => {
    const text = await page.locator("body").innerText();
    const titles = await page.locator("[title],[aria-label]").evaluateAll(nodes => nodes.map(node => `${node.getAttribute("title") ?? ""} ${node.getAttribute("aria-label") ?? ""}`).join("\n"));
    expect(text + titles).not.toMatch(/통화별 증거금 조회|세션 파일|보수적|스냅샷|2일치|운영자|토큰|scripts\//);
    expect(await page.evaluate(() => document.documentElement.scrollWidth <= innerWidth + 1)).toBe(true);
    await page.screenshot({path:path.join(process.env.N13_ARTIFACT_DIR!, `${info.project.name}-f4-${state}.png`),fullPage:true});
    await page.getByTestId("portfolio-accounts-table").screenshot({path:path.join(process.env.N13_ARTIFACT_DIR!, `${info.project.name}-f4-${state}-accounts.png`)});
  };
  await capture("normal");
  failing = true;
  await page.clock.fastForward(60_000);
  await expect(page.getByTestId("portfolio-twr-stale")).toContainText("2026-09-01 기준 마지막 기록");
  await expect(selector).toHaveValue(chosen);
  await expect(page.getByTestId("portfolio-twr-empty")).toContainText("2026-09-01 · 0.00%");
  await expect.poll(() => publicReads).toBeGreaterThanOrEqual(2);
  await capture("kept");
  expect(nonGet).toEqual([]);
  writeFileSync(path.join(process.env.N13_ARTIFACT_DIR!, `${info.project.name}-f4-network.json`), JSON.stringify({nonGet,publicReads,viewport:page.viewportSize(),projection:"in-memory synthetic response; no network dispatch"},null,2));
});
