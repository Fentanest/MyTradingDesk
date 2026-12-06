/**
 * WTS #46 (L43): 종목·세션 전환 첫 프레임에 이전 대상의 가격이 주문 입력칸·
 * 매수 가능 조회로 새어 나가지 않아야 한다.
 *
 * API·SSE·WS는 모두 이 파일이 소유한 오프라인 fixture로 끝낸다. 실주문·외부
 * 요청은 0건이어야 한다. `gateway` 는 WEB_GATEWAY_URL 로 명시된 대상이다.
 */
import { test, expect, type Page } from "../support/authenticated";
import { gateway } from "../support/require-target";

test.use({ launchOptions: { executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH } });

const json = (body: unknown) => ({ status: 200, contentType: "application/json", body: JSON.stringify(body) });

type Fixture = {
  /** `/api/domestic-stock/account/buyable/...` 요청 URL 전부(순서대로). */
  buyable: string[];
  /** 주문 전송(POST /execute 등) 본문 — 실주문 0건 단언용. */
  sends: Record<string, unknown>[];
};

async function fixture(page: Page): Promise<Fixture> {
  const f: Fixture = { buyable: [], sends: [] };
  // ExecutionBrokerContext 기본값(kis)과 fixture 응답의 broker 를 맞춘다.
  await page.addInitScript(() => {
    localStorage.setItem("execution-broker-provider", "ls");
    localStorage.setItem("execution-account-profile", "prod");
  });
  await page.routeWebSocket("**/*", socket => socket.close());
  await page.route("**/api/**", async (route) => {
    const request = route.request();
    const url = new URL(request.url());
    const path = url.pathname;
    const broker = request.headers()["x-execution-broker"] ?? "ls";
    if (path.includes("/buyable/")) f.buyable.push(request.url());
    if (path.includes("/buyable/")) return route.fulfill(json({ status: "success", data: { amount: 10_000_000, quantity: 8 } }));
    if (path.endsWith("/execute") || path.includes("/overseas-stock/order/")) {
      f.sends.push(request.postData() ? JSON.parse(request.postData()!) : {});
      return route.fulfill(json({ status: "success", success: true, dry_run: true, data: { order_id: "mock-order" }, message: "mock-only", logs: [] }));
    }
    if (path === "/api/execution/live-orders") return route.fulfill(json({ enabled: true }));
    if (path.endsWith("/execution/providers")) return route.fulfill(json({
      providers: ["ls", "kis"].map((id) => ({ provider: id, label: id, profiles: ["prod"], fill_kind: "native" })),
      default_provider: "ls", default_profile: "prod",
    }));
    if (path.endsWith("/auth/status")) return route.fulfill(json({ authenticated: true, mode: "prod", hts_id: "mock", cooldown_remaining: 0 }));
    if (path.endsWith("/watchlists/domestic")) return route.fulfill(json({
      status: "success",
      data: {
        configured: true, market: "domestic", count: 2,
        entries: [
          { code: "000660", name: "SK하이닉스", exchange: "kospi", symbol_verified: true },
          { code: "009150", name: "삼성전기", exchange: "kospi", symbol_verified: true },
        ],
      },
    }));
    if (path.includes("/realtime/prices")) {
      const market = url.searchParams.get("market") ?? "UN";
      const codes = (url.searchParams.get("codes") ?? "").split(",").filter(Boolean);
      // 000660 만 실측 시세가 온다. 정규장(J)과 009150 은 미수신 상태다.
      const quotes = market === "J"
        ? []
        : codes.filter((code) => code === "000660").map((code) => ({
          code, market: "kospi",
          feed_mode: market === "NX" ? "nxt" : market === "UN" ? "unified" : "krx",
          price: 1_190_000, change: 1_000, change_pct: 0.08,
          open: 1_180_000, high: 1_200_000, low: 1_170_000,
          trade_volume: 10, acc_volume: 1_000, trade_time: "100000",
          session: market, recv_ts: Date.now(), present: true,
        }));
      return route.fulfill(json({ source: "fixture", quotes }));
    }
    if (path.includes("/realtime/orderbook")) return route.fulfill(json({ source: "fixture", orderbooks: [] }));
    if (path.endsWith("/order/account")) return route.fulfill(json({
      status: "success",
      data: { deposit: { deposit: 10_000_000, total_eval: 10_000_000, purchase_amount: 0, eval_amount: 0, profit_loss: 0 }, holdings: [], holdings_count: 0 },
    }));
    if (path.endsWith("/account/info")) return route.fulfill(json({ status: "success", data: { account_no: "1234567801", product_code: "01" } }));
    if (path.endsWith("/pending") || path.endsWith("/history")) return route.fulfill(json({ status: "success", data: { orders: [], total_count: 0 } }));
    if (path.endsWith("/capability")) return route.fulfill(json({
      supported_order_types: ["limit", "market"], broker, profile: "prod", stock_code: url.searchParams.get("stock_code") ?? "",
      action: url.searchParams.get("action") ?? "BUY", routing_mode: "sor_supported", allowed_venues: ["KRX", "NXT"], venue_order_types: {},
      broker_capabilities: { routing_mode: "sor_supported", requires_account_auth: false, overseas_reference: false },
      default_venue: "KRX", nxt_membership: "Listed", market_trading_date: "20261204", confirmation_scope_id: "kr:scope-a",
      calendar_state: "KnownOpen", basis: "rule_projected", capability_revision: "ls:1",
    }));
    if (path.endsWith("/preview")) {
      const body = request.postDataJSON();
      return route.fulfill(json({
        capability: { supported_order_types: ["limit", "market"], broker, profile: "prod", stock_code: body.stock_code, action: body.action,
          routing_mode: "sor_supported", allowed_venues: ["KRX", "NXT"], default_venue: "KRX", nxt_membership: "Listed",
          broker_capabilities: { routing_mode: "sor_supported", requires_account_auth: false, overseas_reference: false },
          market_trading_date: "20261204", confirmation_scope_id: "kr:scope-a", calendar_state: "KnownOpen", basis: "rule_projected", capability_revision: "ls:1" },
        capability_revision: "ls:1:kr:scope-a", resolved_venue: body.requested_venue || "KRX",
        resolved_order_type_code: body.order_type === "market" ? "03" : "00", resolved_order_type_label: body.order_type === "market" ? "시장가" : "지정가",
        normalized_price: body.price, blocked: false,
      }));
    }
    if (path.includes("/stream") || path.includes("-stream")) return route.abort();
    return route.fulfill(json({ status: "success", data: {}, candles: [], orderbooks: [], items: [], quotes: [] }));
  });
  return f;
}

function zeroSends(f: Fixture) {
  expect(f.sends, "실주문 0건").toEqual([]);
}

const priceInput = (page: Page) => page.getByLabel("가격 (원)", { exact: true });

async function openDesk(page: Page) {
  await page.goto(`${gateway}/trading/markets`, { waitUntil: "domcontentloaded" });
  await expect(page.locator('[data-desk-selected-code="000660"]')).toBeVisible();
  await expect(page.locator('button[data-desk-symbol="009150"]')).toBeVisible();
}

test("종목 전환 첫 프레임부터 이전 종목 가격으로 매수 가능을 조회하지 않는다", async ({ page, isMobile }, info) => {
  test.skip(isMobile, "국장 데스크 데스크톱 주문 입력 흐름");
  const f = await fixture(page);
  try {
    await openDesk(page);
    // 000660 의 실측가가 주문 입력칸에 시드된다.
    await expect(priceInput(page)).toHaveValue("1,190,000");
    await expect.poll(() => f.buyable.some((url) => url.includes("/buyable/000660") && url.includes("price=1190000"))).toBe(true);

    f.buyable.length = 0;
    await page.locator('button[data-desk-symbol="009150"]').click();
    await expect(page.locator('[data-desk-selected-code="009150"]')).toBeVisible();
    // 009150 은 시세 미수신 → 빈칸. 이전 종목 가격이 입력칸·조회로 넘어가면 안 된다.
    await expect(priceInput(page)).toHaveValue("");
    await page.screenshot({ path: info.outputPath("01-symbol-switch-empty.png") });
    await page.waitForTimeout(600);
    await expect(priceInput(page)).toHaveValue("");
    expect(f.buyable.filter((url) => url.includes("/buyable/009150")), "009150 + 이전 가격(1190000) 조회 0건").toEqual([]);
  } finally { zeroSends(f); }
});

test("세션 전환(통합→정규장)에서 수동 입력·프리필 가격이 남지 않는다", async ({ page, isMobile }, info) => {
  test.skip(isMobile, "국장 데스크 데스크톱 주문 입력 흐름");
  const f = await fixture(page);
  try {
    await openDesk(page);
    await expect(priceInput(page)).toHaveValue("1,190,000");
    // 사용자가 가격을 직접 고친 상태를 재현한다.
    await priceInput(page).fill("1180000");
    await expect(priceInput(page)).toHaveValue("1,180,000");
    // 수동 입력 가격이 실제 buyable 조회에 쓰였음을 먼저 확인한다(전환 뒤 단언이 공허하지 않게).
    await expect.poll(() => f.buyable.some((url) => url.includes("/buyable/000660") && url.includes("price=1180000"))).toBe(true);

    f.buyable.length = 0;
    await page.getByRole("button", { name: "정규장", exact: true }).click();
    // 새 세션(정규장)은 시세 미수신 → 이전 세션 가격이 남으면 안 된다.
    await expect(priceInput(page)).toHaveValue("");
    await page.screenshot({ path: info.outputPath("02-session-switch-empty.png") });
    await page.waitForTimeout(600);
    await expect(priceInput(page)).toHaveValue("");
    expect(f.buyable, "가격이 없으면 매수 가능 조회를 보내지 않는다").toEqual([]);
  } finally { zeroSends(f); }
});
