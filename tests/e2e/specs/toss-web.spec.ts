/** TOSSWEB: actual portfolio + desk pages, synthetic account values only.
 * Run with existing offline fixture and an isolated local Next server. */
import path from "node:path";
import { expect, test } from "../support/n13-offline";
import { stage3Page, stage3ReadRoutes } from "../support/n13-stage3-fixture";
const gateway = process.env.WEB_GATEWAY_URL!;
const artifacts = process.env.N13_ARTIFACT_DIR!;
const amount = (krw: number, usd: number) => ({ krw, usd });
const fixture = () => ({ source: "토스 웹", status: "ok", expires_at: "2026-10-20T14:00:00Z", expiring: true,
 bonds: { status: "ok", as_of: "2026-10-19T14:00:00Z", data: { evaluatedAmount: amount(140000,100), items: [{ productCode: "BOND-FIX", productName: "미국 국채 (합성)", maturityDate: "2030-01-01", quantity: 2, type: "BOND", evaluatedAmount: amount(140000,100), profitLossAmount: amount(1400,1) }] } },
 realized: { status: "ok", as_of: "2026-10-19T14:00:00Z", data: { month: "2026-10", total: amount(2800,2), items: [{ baseDate: "2026-10-03", productCode: "STOCK-FIX", symbol: "FIX", productName: "합성 주식", quantity: 1, profitLossAmount: amount(2800,2), commission: amount(14,0.01), tax: amount(0,0) }] } },
});
const json = (data: unknown) => ({ status: 200, contentType: "application/json", body: JSON.stringify(data) });
test("TOSSWEB portfolio and desk show bonds, realized and last values", async ({ page, isMobile }, info) => {
 test.setTimeout(120000);
 await page.addInitScript(() => { localStorage.setItem("execution-broker-provider", "toss"); });
 let web = fixture();
 await page.route("**/api/portfolio/toss-web**", r => {
  if (new URL(r.request().url()).pathname.endsWith("/details")) {
   return r.fulfill(r.request().headers().authorization === "Bearer fixture-operator" ? json(web) : { status: 401, contentType: "application/json", body: "{}" });
  }
  const { expires_at: _, ...summary } = web;
  const { items: _b, ...bonds } = web.bonds.data;
  const { items: _s, ...realized } = web.realized.data;
  return r.fulfill(json({ ...summary, bonds: { ...web.bonds, data: bonds }, realized: { ...web.realized, data: realized } }));
 });
 const data = stage3Page();
 data.valuations[0].broker = "toss"; data.valuations[0].broker_label = "토스증권";
 data.holdings[0].broker = "toss"; data.holdings[0].broker_label = "토스증권";
 await stage3ReadRoutes(page, data);
 await page.route("**/api/portfolio/projection", r => r.fulfill({ status: 503, contentType: "application/json", body: '{"error":"synthetic_projection_unavailable"}' }));
 await page.goto(`${gateway}/portfolio`, { waitUntil: "domcontentloaded" });
 const panel = page.getByRole("region", { name: "토스 웹 채권 및 실현손익" });
 await expect(panel).toContainText("상세는 운영자 인증 필요");
 await expect(panel.getByText("미국 국채 (합성)", { exact: true })).toHaveCount(0);
 await panel.getByLabel("운영자 토큰 (메모리 전용)").fill("fixture-operator");
 await expect(panel.getByText("미국 국채 (합성)", { exact: true })).toBeVisible();
 await expect(panel).toContainText("2,800 KRW / 2 USD");
 await expect(panel).toContainText("24시간 미만");
 await expect(panel).toContainText("2026-10-19 23:00:00 KST");
 await panel.scrollIntoViewIfNeeded();
 await page.screenshot({ path: path.join(artifacts, `${info.project.name}-portfolio.png`), fullPage: true });
 web = { ...web, status: "partial", bonds: { ...web.bonds, status: "timeout" }, realized: { ...web.realized, status: "rate_limited" } };
 await expect(panel).toContainText("마지막 값", { timeout: 10000 });
 await expect(panel).toContainText("응답 시간 초과");
 await page.screenshot({ path: path.join(artifacts, `${info.project.name}-last-value.png`), fullPage: true });

 await page.route("**/api/auth/status", r => r.fulfill(json({ authenticated: true, mode: "prod", hts_id: "fixture", cooldown_remaining: 0 })));
 await page.route("**/api/domestic-stock/account/info", r => r.fulfill(json({status:"success", data:{provider:"toss",provider_display:"토스증권",account_no:"합성 계좌",account_no_full:"fixture-account"}})));
 await page.route("**/api/overseas-stock/account/inquire-balance?**", r => r.fulfill(json({rt_cd:"0",output1:[{ovrs_pdno:"AAPL",ovrs_cblc_qty:"2",ord_psbl_qty:"2",pchs_avg_pric:"200",now_pric2:"250",ovrs_stck_evlu_amt:"500",frcr_evlu_pfls_amt:"100",evlu_pfls_rt:"25",tr_crcy_cd:"USD"}],output2:{frcr_buy_amt_smtl2:"400",tot_evlu_pfls_amt:"100",tot_pftrt:"25",cash_amount:250,total_eval:750,valuation_status:"complete"}})));
 await page.route("**/api/markets/watchlists/overseas",r=>r.fulfill(json({status:"success",data:{market:"overseas",configured:true,count:1,entries:[{symbol:"AAPL",name:"Apple",exchange:"NAS"}]}})));
 await page.route("**/api/markets/overseas/session-authority?**", r => {
  const now = Math.floor(Date.now() / 1000);
  return r.fulfill(json({ schema_version: 1, market: "us", exchange: "NAS", state: "open", reason: "fixture_regular", as_of: now, valid_until: now + 30, active_session: "regular", trading_date: "2026-10-19", session_start_ts: now - 60, calendar_state: "confirmed_open", basis: "confirmed", slot_generation: "a".repeat(64), calendar_generation: "b".repeat(64), authority_generation: "c".repeat(64) }));
 });
 const balanceReady = page.waitForResponse(r => r.url().includes("/api/overseas-stock/account/inquire-balance?"));
 await page.goto(`${gateway}/markets/overseas-stock`, { waitUntil: "domcontentloaded" });
 await balanceReady;
 if (isMobile) {
  await expect(page.locator(".ds-mobile-account-strip")).toContainText("총 평가");
  await expect(page.locator(".ds-mobile-account-strip")).toContainText("750");
  await expect(page.locator(".ds-mobile-account-strip")).toContainText("총자산(현금·채권 포함)");
  await expect(page.locator(".ds-mobile-account-strip")).toContainText("850");
  await page.locator(".ds-mobile-account-strip").click();
 } else {
  const accountTab = page.getByRole("button", { name: "계좌", exact: true });
  await accountTab.click();
  await expect(accountTab).toHaveClass(/ds-btn--primary/);
 }
 await expect(panel).toContainText("상세는 운영자 인증 필요");
 await expect(panel.getByText("미국 국채 (합성)", { exact: true })).toHaveCount(0);
 await panel.getByLabel("운영자 토큰 (메모리 전용)").fill("fixture-operator");
 await expect(panel.getByText("미국 국채 (합성)", { exact: true })).toBeVisible();
 await expect(panel).toContainText("850 USD");
 await expect(panel).toContainText("마지막 값");
 await panel.scrollIntoViewIfNeeded();
 await panel.screenshot({ path: path.join(artifacts, `${info.project.name}-desk.png`) });
 await panel.getByLabel("운영자 토큰 (메모리 전용)").fill("wrong-fixture");
 await expect(panel).toContainText("운영자 인증 실패");
 await expect(panel.getByText("미국 국채 (합성)", { exact: true })).toHaveCount(0);
 expect(await page.evaluate(() => document.documentElement.scrollWidth - innerWidth)).toBeLessThanOrEqual(1);
});
