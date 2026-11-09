/** N6: API/SSE/WS mocked before navigation; each regression asserts real sends=0. */
import { mkdirSync, writeFileSync } from "node:fs";
import path from "node:path";
import { brokerCapabilities } from "../support/broker-capabilities.generated";
import { test, expect, type Page } from "../support/authenticated";
test.use({ launchOptions: { executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH } });
const gateway = process.env.WEB_GATEWAY_URL ?? "http://127.0.0.1:8080";
const artifactDir = process.env.N13_ARTIFACT_DIR ?? "/tmp/n13-step1-artifacts";
const json = (body: unknown) => ({ status: 200, contentType: "application/json", body: JSON.stringify(body) });
type Fixture = { orderTypes: string[]; capBrokers: string[]; types: Record<string,string[]>; tradingDate: string; scope: string; revision: number; allowed: string[]; calendar: string; membership: string; quoteMode: "live" | "daily_close" | "feed_snapshot"; sends: Record<string, unknown>[]; previews: Record<string, unknown>[]; real: number; api: Set<string>; mocked: Set<string> };
async function fixture(page: Page, provider = "ls", market = "kr"): Promise<Fixture> {
  const f: Fixture = { orderTypes: market === "kr" || provider === "kiwoom" ? ["limit", "market"] : ["limit"], capBrokers: [], types: { KRX: ["limit","market"], NXT: ["limit","market"] }, tradingDate: "20260904", scope: `${market}:scope-a`, revision: 1, allowed: ["KRX", "NXT"], calendar: "KnownOpen", membership: "Listed", quoteMode: "live", sends: [], previews: [], real: 0, api: new Set(), mocked: new Set() };
  await page.clock.setFixedTime(new Date("2026-09-04T14:00:00Z"));
  await page.addInitScript((provider) => { localStorage.setItem("execution-broker-provider", provider); localStorage.setItem("execution-account-profile", "prod"); }, provider);
  await page.routeWebSocket("**/*", (socket) => socket.close());
  page.on("request", (r) => { if (r.url().includes("/api/")) f.api.add(r.url()); });
  page.on("requestfinished", (r) => { if (r.url().includes("/api/") && !f.mocked.has(r.url())) f.real += 1; });
  await page.route("**/api/**", async (route) => {
    const request = route.request(); const url = new URL(request.url()); const path = url.pathname; f.mocked.add(request.url());
    if (path === "/api/execution/live-orders") return route.fulfill(json({ enabled: true }));
    const broker = request.headers()["x-execution-broker"] ?? provider;
    const cap = { supported_order_types: f.orderTypes, broker, broker_capabilities: brokerCapabilities(broker), profile: "prod", stock_code: market === "us" ? "AAPL" : "005930", action: url.searchParams.get("action") || "BUY", routing_mode: broker === "ls" ? "explicit_exchange" : broker === "toss" ? "account_level" : "sor_supported", allowed_venues: f.allowed, venue_order_types: f.types, default_venue: f.membership === "Unknown" ? "" : f.allowed[0] || "", nxt_membership: f.membership, market_trading_date: f.tradingDate, confirmation_scope_id: f.scope, calendar_state: f.calendar, basis: "rule_projected", capability_revision: `${broker}:${f.revision}` };
    if (path.endsWith("/capability")) { f.capBrokers.push(broker); return route.fulfill(json(cap)); }
    if (path.endsWith("/preview")) { const body = request.postDataJSON(); f.previews.push(body); return route.fulfill(json({ capability: cap, capability_revision: `${cap.capability_revision}:${f.scope}:${JSON.stringify(body)}`, resolved_venue: body.requested_venue || "NXT", resolved_order_type_code: body.order_type === "market" ? "03" : "00", resolved_order_type_label: body.order_type === "market" ? "시장가" : "지정가", normalized_price: body.price, blocked: false })); }
    if (path.endsWith("/execute") || path.endsWith("/cancel") || (path.includes("/overseas-stock/order/") && request.method() === "POST")) { const body = request.postDataJSON(); f.sends.push(body); return route.fulfill(json({ status: "success", success: true, dry_run: !!body.dry_run, data: { order_id: "mock-order" }, message: "mock-only", logs: [] })); }
    if (path.endsWith("/overseas-stock/capabilities")) return route.fulfill(json({ broker, overseas: true, reservation: false, session: "regular", policy: { enabled: true, verification: "verified", note: "mock" }, sessions: {} }));
    if (path.endsWith("/markets/overseas/session-authority")) {
      const asOf = Math.floor(Date.parse("2026-09-04T14:00:00Z") / 1000);
      return route.fulfill(json({ schema_version: 1, market: "us", exchange: url.searchParams.get("exchange") ?? "NAS", state: "open", reason: "mock_regular", as_of: asOf, valid_until: asOf + 30, active_session: "regular", trading_date: "2026-09-04", session_start_ts: asOf - 60, calendar_state: "confirmed_open", basis: "confirmed", slot_generation: "a".repeat(64), calendar_generation: "b".repeat(64), authority_generation: "c".repeat(64) }));
    }
    if (path.endsWith("/symbols/overseas/search")) return route.fulfill(json({ items: [{ symbol: "AAPL", name: "Apple", exchange: "NAS" }] }));
    if (path.endsWith("/watchlists/overseas")) return route.fulfill(json({ status: "success", data: { configured: true, market: "overseas", count: 1, entries: [{ symbol: "AAPL", name: "Apple", exchange: "NAS" }] } }));
    if (path.endsWith("/inquire-psamount")) return route.fulfill(json({ rt_cd: "0", output: { ovrs_ord_psbl_amt: "1000000", max_ord_psbl_qty: "100" } }));
    if (path.endsWith("/auth/status")) return route.fulfill(json({ authenticated: true, mode: "prod", hts_id: "mock", cooldown_remaining: 0 }));
    if (path.endsWith("/execution/providers")) return route.fulfill(json({ providers: ["ls", "kis", "kiwoom", "toss"].map((id) => ({ provider: id, label: id, profiles: ["prod"], fill_kind: "native" })), default_provider: "ls", default_profile: "prod" }));
    if (path.endsWith("/watchlists/domestic")) return route.fulfill(json({ status: "success", data: { configured: true, market: "domestic", count: 1, entries: [{ code: "005930", name: "삼성전자", exchange: "kospi" }] } }));
    if (path.includes("/realtime/prices")) {
      if (f.quoteMode !== "live" && url.searchParams.get("include_stale") === "true") return route.fulfill(json({ source: "mock", market: "kr", quote_axis: "unified", quotes: [{ kind: "snapshot", market: "kr", symbol: "005930", quote_axis: "unified", price: 71300, source: f.quoteMode, price_date: "2026-09-03", quoted_at: f.quoteMode === "daily_close" ? null : "2026-09-03T06:29:59Z", observed_at: "2026-09-04T14:00:00Z", stale_reason: f.quoteMode === "daily_close" ? "official_daily_close" : "trading_day_elapsed", durable_at: f.quoteMode === "daily_close" ? null : "2026-09-03T06:30:00Z" }] }));
      return route.fulfill(json({ source: "mock", quotes: [{ code: market === "us" ? "AAPL" : "005930", price: market === "us" ? 200 : 70000, change: 100, change_pct: 0.2, open: 69900, high: 71000, low: 69500, acc_volume: 10000, trade_volume: 100, present: true, recv_ts: Date.now(), market: url.searchParams.get("market") || "UN", ...(market === "us" ? { session: "regular", session_code: "regular", date: "20260904", trade_time: "100000", tz: "America/New_York" } : {}) }] }));
    }
    if (path.includes("/buyable/")) return route.fulfill(json({ status: "success", data: { amount: 10000000, quantity: 100 } }));
    if (path.endsWith("/order/account")) return route.fulfill(json({ status: "success", data: { deposit: { deposit: 10000000, total_eval: 10000000, purchase_amount: 0, eval_amount: 0, profit_loss: 0 }, holdings: [], holdings_count: 0 } }));
    if (path.endsWith("/account/info")) return route.fulfill(json({ status: "success", data: { account_no: "1234567801", product_code: "01" } }));
    if (path.endsWith("/pending") || path.endsWith("/history")) return route.fulfill(json({ status: "success", data: { orders: [], total_count: 0 } }));
    if (path.includes("/stream") || path.includes("-stream")) return route.abort();
    return route.fulfill(json({ status: "success", data: {}, candles: [], orderbooks: [], items: [] }));
  }); return f;
}
async function openTicket(page: Page, mobile: boolean, market = "kr") {
  await page.goto(`${gateway}/trading/markets${market === "us" ? "/overseas-stock" : ""}`, { waitUntil: "domcontentloaded" });
  if (mobile) { await page.locator("button[data-desk-symbol]").first().click(); await page.getByTestId("desk-mobile-cta").getByRole("button", { name: /매수/ }).click(); }
  // The SSR checkbox can be clicked before desk hydration, then reset unchecked.
  if (!mobile) await expect(page.locator(`[data-desk-selected-code="${market === "us" ? "AAPL" : "005930"}"]`)).toBeVisible();
  await expect(page.getByTestId("order-venue")).toBeVisible();
  await page.getByLabel("실전 주문 동의", { exact: false }).check();
  await expect(page.getByLabel("실전 주문 동의", { exact: false })).toBeChecked();
  await expect(page.getByRole("button", { name: "주문 전송", exact: true })).toBeEnabled();
}
async function submit(page: Page) { await page.getByRole("button", { name: "주문 전송", exact: true }).click(); }
function zeroSends(f: Fixture) { expect(f.real, "실주문=0 키움=0 LS/KIS 실전송=0").toBe(0); expect([...f.api].filter((url) => !f.mocked.has(url)), "all API requests mocked").toEqual([]); }

test("확인 항목·동일 스냅샷·당일 생략·서버 경계 재확인", async ({ page, isMobile }, info) => {
  const f = await fixture(page); try {
    await openTicket(page, isMobile); await submit(page);
    const dialog = page.getByRole("dialog", { name: "신규 주문 확인", exact: true }); await expect(dialog).toBeVisible();
    for (const label of ["매수/매도", "수량", "가격", "주문유형", "거래소", "예상 금액"]) await expect(dialog.getByText(label, { exact: true })).toBeVisible();
    await expect(page.getByTestId("order-calendar-basis")).toContainText("규정 기준");
    await expect(dialog.getByText("거래일·세션: 규정 기준",{exact:true})).toBeVisible();
    await page.screenshot({path:info.outputPath("order-confirm.png")});
    expect(f.sends).toHaveLength(0); await dialog.getByLabel("오늘 다시 묻지 않음").check(); await dialog.getByRole("button", { name: "확인 후 전송" }).click();
    await expect.poll(() => f.sends.length).toBe(1); expect(f.sends[0].venue).toBe(f.previews[0].requested_venue); expect(f.sends[0].quantity).toBe(f.previews[0].quantity); expect(f.sends[0].capability_revision).toBeTruthy();
    await expect(page.getByRole("button", { name: "주문 전송", exact: true })).toBeEnabled(); await submit(page); await expect.poll(() => f.sends.length).toBe(2); await expect(dialog).toBeHidden();
    f.scope = "kr:scope-b"; await expect(page.getByRole("button", { name: "주문 전송", exact: true })).toBeEnabled(); await submit(page); await expect(dialog).toBeVisible(); expect(f.sends).toHaveLength(2);
  } finally { zeroSends(f); }
});
test("시장가·Unknown·dry-run은 확인 생략을 사용하지 않는다", async ({ page, isMobile }) => {
  const f = await fixture(page); try {
    await openTicket(page, isMobile); await page.getByRole("button", { name: "시장가", exact: true }).click(); await submit(page);
    const dialog = page.getByRole("dialog", { name: "신규 주문 확인", exact: true }); await expect(dialog.getByLabel("오늘 다시 묻지 않음")).toBeDisabled(); await dialog.getByRole("button", { name: "돌아가기", exact: true }).click();
    f.calendar = "Unknown"; await page.getByRole("button", { name: "지정가", exact: true }).click(); await submit(page); await expect(dialog.getByLabel("오늘 다시 묻지 않음")).toBeDisabled(); await dialog.getByRole("button", { name: "돌아가기", exact: true }).click();
    await page.getByLabel("주문 점검 (전송 안 함)", { exact: false }).check(); await page.getByRole("button", { name: "주문 점검" }).click(); await expect.poll(() => f.sends.length).toBe(1); expect(f.sends[0].dry_run).toBe(true); await expect(dialog).toBeHidden();
    expect(await page.evaluate(() => Object.keys(localStorage).filter((key) => key.startsWith("desk-order-confirm:")))).toEqual([]);
  } finally { zeroSends(f); }
});
test("열린 확인창에서 scope가 바뀌면 전송 0건", async ({ page, isMobile }) => {
  const f = await fixture(page); try {
    await openTicket(page, isMobile); await submit(page); const dialog = page.getByRole("dialog", { name: "신규 주문 확인", exact: true }); await expect(dialog).toBeVisible(); f.scope = "kr:next-open";
    await dialog.getByRole("button", { name: "확인 후 전송" }).click(); await expect(page.getByText("거래일·거래소 또는 주문 정책이 변경되었습니다. 다시 확인해 주세요", { exact: false })).toBeVisible(); expect(f.sends).toHaveLength(0);
  } finally { zeroSends(f); }
});
for (const provider of ["ls", "kis", "kiwoom", "toss"]) test(`${provider} capability 기반 거래소 선택 렌더`, async ({ page, isMobile }) => {
  const f = await fixture(page, provider); try {
    await openTicket(page, isMobile); const text = page.getByText("주문 거래소", { exact: true }); if (provider === "ls") { await expect(text).toBeVisible(); expect(f.capBrokers.every((broker) => broker === "ls"), "hydration 전 KIS capability 0").toBe(true); } else await expect(text).toHaveCount(0); expect(f.sends).toHaveLength(0);
  } finally { zeroSends(f); }
});

for (const damage of ["other-market", "malformed", "schema", "storage-error"]) test(`스킵 ${damage} fail-closed`, async ({ page, isMobile }) => {
  const f = await fixture(page); try {
    await openTicket(page, isMobile);
    await page.evaluate((damage) => {
      const key = `desk-order-confirm:v1:${damage === "other-market" ? "us" : "kr"}:kr:scope-a`;
      localStorage.setItem(key, damage === "malformed" ? "broken" : JSON.stringify({ version: damage === "schema" ? 9 : 1, market: damage === "other-market" ? "us" : "kr", scope: "kr:scope-a", confirmed: true }));
      if (damage === "storage-error") { const original = Storage.prototype.getItem; Storage.prototype.getItem = function (key) { if (key.startsWith("desk-order-confirm:")) throw new Error("test storage unavailable"); return original.call(this,key); }; }
    }, damage);
    await submit(page); await expect(page.getByRole("dialog", { name: "신규 주문 확인", exact: true })).toBeVisible(); expect(f.sends).toHaveLength(0);
  } finally { zeroSends(f); }
});
test("브로커 왕복 변경은 옛 스킵을 부활시키지 않는다", async ({ page, isMobile }) => {
  const f = await fixture(page); try {
    await openTicket(page,isMobile);
    await page.evaluate(() => localStorage.setItem("desk-order-confirm:v1:kr:kr:scope-a",JSON.stringify({version:1,market:"kr",scope:"kr:scope-a",confirmed:true})));
    for (const broker of ["kis","ls"]) {
      await page.evaluate((broker) => { localStorage.setItem("execution-broker-provider",broker); window.dispatchEvent(new StorageEvent("storage",{key:"execution-broker-provider",newValue:broker})); },broker);
      await expect.poll(() => page.evaluate(() => Object.keys(localStorage).filter((key) => key.startsWith("desk-order-confirm:")).length)).toBe(0);
      await page.waitForTimeout(200);
    }
    await expect(page.getByRole("button",{name:"주문 전송",exact:true})).toBeEnabled(); await submit(page); await expect(page.getByRole("dialog", { name: "신규 주문 확인", exact: true })).toBeVisible(); expect(f.sends).toHaveLength(0);
  } finally { zeroSends(f); }
});
test("거래소 무효는 다시 허용되어도 재선택 전 제출 차단", async ({ page, isMobile }) => {
  const f = await fixture(page); try {
    await openTicket(page,isMobile);
    await page.getByTestId("order-venue").locator("..").getByRole("button",{name:"NXT",exact:true}).click();
    f.allowed=["KRX"]; f.revision++;
    await expect(page.getByTestId("desk-submit-reason")).toContainText("다시 선택");
    f.allowed=["KRX","NXT"]; f.revision++;
    await expect(page.getByRole("button",{name:"주문 전송",exact:true})).toBeDisabled();
    await page.getByTestId("order-venue").locator("..").getByRole("button",{name:"KRX",exact:true}).click();
    await expect(page.getByRole("button",{name:"주문 전송",exact:true})).toBeEnabled(); await submit(page); await expect(page.getByRole("dialog",{name:"신규 주문 확인",exact:true})).toBeVisible(); expect(f.sends).toHaveLength(0);
  } finally { zeroSends(f); }
});
test("설정에서 확인창 즉시 복구", async ({ page,isMobile }) => {
  const f=await fixture(page); try {
    await openTicket(page,isMobile);
    await page.evaluate(() => localStorage.setItem("desk-order-confirm:v1:kr:kr:scope-a",JSON.stringify({version:1,market:"kr",scope:"kr:scope-a",confirmed:true})));
    if(isMobile) { await page.getByRole("dialog",{name:"주문 티켓",exact:true}).getByRole("button",{name:"주문 티켓 닫기",exact:true}).click(); await page.getByRole("button",{name:"관심 종목으로 돌아가기",exact:true}).click(); }
    await page.getByRole("button",{name:"설정",exact:true}).click();
    await page.getByRole("dialog",{name:"데스크 설정"}).getByRole("button",{name:"주문 확인창 다시 켜기"}).click();
    expect(await page.evaluate(() => Object.keys(localStorage).filter((key)=>key.startsWith("desk-order-confirm:")))).toEqual([]);
    expect(f.sends).toHaveLength(0);
  } finally { zeroSends(f); }
});

test("미장 거래일 변경은 스킵을 유지하고 premarket scope 변경은 재확인", async ({ page,isMobile }) => {
 const f=await fixture(page,"ls","us"); try {
  await openTicket(page,isMobile,"us"); await submit(page);
  const dialog=page.getByRole("dialog",{name:"신규 주문 확인",exact:true}); await expect(dialog).toBeVisible();
  await dialog.getByLabel("오늘 다시 묻지 않음").check(); await dialog.getByRole("button",{name:"확인 후 전송"}).click(); await expect.poll(()=>f.sends.length).toBe(1);
  expect(f.sends[0].OVRS_EXCG_CD).toBe("NASD");
  f.tradingDate="20260905"; await expect(page.getByRole("button",{name:"주문 전송",exact:true})).toBeEnabled(); await submit(page); await expect.poll(()=>f.sends.length).toBe(2); await expect(dialog).toBeHidden();
  f.scope="us:premarket-next"; await expect(page.getByRole("button",{name:"주문 전송",exact:true})).toBeEnabled(); await submit(page); await expect(dialog).toBeVisible(); expect(f.sends).toHaveLength(2);
 } finally { zeroSends(f); }
});

test("거래소와 주문유형 불일치는 UI 제출도 차단", async ({ page,isMobile }) => {
 const f=await fixture(page); try {
  await openTicket(page,isMobile); f.types.KRX=["limit"]; f.revision++;
  await page.getByRole("button",{name:"시장가",exact:true}).click();
  await expect(page.getByTestId("desk-submit-reason")).toContainText("현재 주문유형");
  await expect(page.getByRole("button",{name:"주문 전송",exact:true})).toBeDisabled();
  await page.getByTestId("order-venue").locator("..").getByRole("button",{name:"NXT",exact:true}).click();
  await expect(page.getByRole("button",{name:"주문 전송",exact:true})).toBeEnabled(); await submit(page);
  await expect(page.getByRole("dialog",{name:"신규 주문 확인",exact:true}).getByLabel("오늘 다시 묻지 않음")).toBeDisabled(); expect(f.sends).toHaveLength(0);
 } finally {zeroSends(f);}
});

for (const snapshotSource of ["daily_close", "feed_snapshot"] as const) test(`${snapshotSource} 표시값은 주문 가격·API 인자로 쓰지 않는다`, async ({ page, isMobile }) => {
  const f = await fixture(page);
  f.quoteMode = snapshotSource;
  try {
    await page.goto(`${gateway}/trading/markets`, { waitUntil: "domcontentloaded" });
    if (isMobile) {
      await page.locator('button[data-desk-symbol="005930"]').click();
      await page.getByTestId("desk-mobile-cta").getByRole("button", { name: /매수/ }).click();
    } else {
      await expect(page.locator('[data-desk-selected-code="005930"]')).toBeVisible();
    }
    await expect(page.locator("[data-desk-current-price]")).toContainText("71,300");
    await expect(page.locator("[data-desk-price-source]")).toContainText(snapshotSource === "daily_close" ? "일봉 종가" : "마지막 체결");
    // The ordinary quote poll is 70,000, while the visible snapshot is 71,300.
    // Only the poll price may seed this order ticket.
    await expect(page.getByLabel("가격 (원)", { exact: true })).toHaveValue("70,000");
    const proofDir = path.join(artifactDir, "snapshot-order", snapshotSource);
    mkdirSync(proofDir, { recursive: true });
    await page.screenshot({ path: path.join(proofDir, "display-and-order-input.png") });
    await page.getByLabel("실전 주문 동의", { exact: false }).check();
    await expect(page.getByRole("button", { name: "주문 전송", exact: true })).toBeEnabled();
    await submit(page);
    const dialog = page.getByRole("dialog", { name: "신규 주문 확인", exact: true });
    await expect(dialog).toBeVisible();
    expect(f.previews.at(-1)?.price).toBe(70000);
    await dialog.getByRole("button", { name: "확인 후 전송" }).click();
    await expect.poll(() => f.sends.length).toBe(1);
    expect(f.sends[0].price).toBe(70000);
    expect(f.previews.every((body) => body.price !== 71300)).toBe(true);
    expect(f.sends.every((body) => body.price !== 71300)).toBe(true);
    writeFileSync(path.join(proofDir, "mock-arguments.json"), JSON.stringify({ snapshot_source: snapshotSource, displayed_snapshot_price: 71300, input_price: 70000, preview_prices: f.previews.map(body => body.price), execute_prices: f.sends.map(body => body.price), non_mock_requests: f.real }, null, 2));
  } finally { zeroSends(f); }
});

for (const market of ["kr", "us"]) test(`R3 주문유형 화면 ${market}`, async ({ page, isMobile }, info) => {
  test.skip(isMobile, "1440 화면 기록은 데스크톱에서 수행");
  const f = await fixture(page, "kiwoom", market);
  try {
    await page.emulateMedia({ colorScheme: "light" });
    await page.addInitScript(() => localStorage.setItem("theme", "light"));
    await page.goto(`${gateway}/trading/markets${market === "us" ? "/overseas-stock" : ""}`, { waitUntil: "domcontentloaded" });
    await expect(page.locator(`[data-desk-selected-code="${market === "us" ? "AAPL" : "005930"}"]`)).toBeVisible();
    await expect(page.getByRole("button", { name: "지정가", exact: true })).toBeVisible();
    await page.screenshot({ path: info.outputPath(`r3-${market}-light-1440.png`) });
    expect(f.sends).toHaveLength(0);
  } finally { zeroSends(f); }
});

test("R3 미국 지원 시장가와 변경된 주문유형을 같은 제출 경로로 검증", async ({ page, isMobile }) => {
  const f = await fixture(page, "kiwoom", "us");
  try {
    await openTicket(page, isMobile, "us");
    await page.getByRole("button", { name: "시장가", exact: true }).click();
    await expect(page.getByLabel("가격 (USD)", { exact: true })).toBeDisabled();
    await submit(page);
    const dialog = page.getByRole("dialog", { name: "신규 주문 확인", exact: true });
    await expect(dialog.getByLabel("오늘 다시 묻지 않음")).toBeDisabled();
    expect(f.previews.at(-1)?.order_type).toBe("market");
    expect(f.previews.at(-1)?.price).toBe(0);
    await dialog.getByRole("button", { name: "확인 후 전송" }).click();
    await expect.poll(() => f.sends.length).toBe(1);
    expect(f.sends[0].ORD_DVSN).toBe("03");
    expect(f.sends[0].OVRS_ORD_UNPR).toBe("0.00");
    f.orderTypes = ["limit"]; f.revision++;
    await expect(page.getByRole("button", { name: "시장가", exact: true })).toHaveCount(0);
    await expect(page.getByRole("button", { name: "주문 전송", exact: true })).toBeDisabled();
    expect(f.sends).toHaveLength(1);
  } finally { zeroSends(f); }
});


for (const market of ["kr", "us"]) test(`실전 기본 잠금 안내 ${market}`, async ({ page, isMobile }, info) => {
  const f = await fixture(page, "ls", market);
  try {
    await page.route("**/api/execution/live-orders", route => { f.mocked.add(route.request().url()); return route.fulfill(json({ enabled: false })); });
    await page.goto(`${gateway}/trading/markets${market === "us" ? "/overseas-stock" : ""}`, { waitUntil: "domcontentloaded" });
    if (isMobile) {
      await page.locator("button[data-desk-symbol]").first().click();
      await page.getByTestId("desk-mobile-cta").getByRole("button", { name: /매수/ }).click();
    }
    await expect(page.getByTestId("desk-submit-reason")).toContainText("실전 주문이 꺼져 있습니다");
    await expect(page.getByRole("button", { name: "주문 전송", exact: true })).toBeDisabled();
    await page.screenshot({ path: info.outputPath(`live-orders-off-${market}.png`) });
    await page.getByLabel("주문 점검 (전송 안 함)", { exact: false }).check();
    await expect(page.getByRole("button", { name: "주문 점검", exact: true })).toBeEnabled();
    expect(f.sends).toHaveLength(0);
  } finally { zeroSends(f); }
});


test("실전 잠금 전 주문 패널", async ({ page, isMobile }, info) => {
  const f = await fixture(page);
  try {
    await openTicket(page, isMobile);
    await page.screenshot({ path: info.outputPath("live-orders-before.png") });
    expect(f.sends).toHaveLength(0);
  } finally { zeroSends(f); }
});
