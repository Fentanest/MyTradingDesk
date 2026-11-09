import { installAuctionFixture, measureAuctionBook } from "../support/n13-auction";
import { brokerCapabilities } from "../support/broker-capabilities.generated";
import type { Locator, Page } from "@playwright/test";
import { expect, test } from "../support/n13-offline";

// 제품은 현재 접속 호스트명 + :8081/backtest/ 로 링크를 만든다(frontend-shared nav/services.ts). 기본 시험 게이트웨이가 127.0.0.1 이므로 기본 기대값도 127.0.0.1.
const BACKTEST_URL = process.env.WTS_E2E_BACKTEST_URL ?? "http://127.0.0.1:8081/backtest/";

test.use({ serviceWorkers: "block", video: "off", launchOptions: { executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH } });

const gateway = process.env.WEB_GATEWAY_URL ?? "http://127.0.0.1:8080";

async function expectNoPageOverflow(page: Page) {
  await expect.poll(() => page.evaluate(() =>
    Math.max(
      document.documentElement.scrollWidth - document.documentElement.clientWidth,
      document.body.scrollWidth - document.body.clientWidth,
      ...[...document.querySelectorAll<HTMLElement>("[data-testid='market-desk'], .ds-desk-mobile-symbol-scroll")]
        .map((element) => element.scrollWidth - element.clientWidth),
    ),
  )).toBeLessThanOrEqual(1);
}

async function openFirstSymbol(page: Page) {
  const first = page.locator("button[data-desk-symbol]").first();
  await expect(first).toBeVisible();
  await first.click();
  await expect(page.getByTestId("desk-mobile-symbol")).toBeVisible();
}

async function expectDeskChartHeight(page: Page) {
  const chartBox = await page.locator("[data-desk-chart-viewport]").boundingBox();
  expect(chartBox?.height).toBeGreaterThanOrEqual(300);
}

async function expectTargetAtLeast(locator: Locator, size: number) {
  const box = await locator.boundingBox();
  expect(box?.width).toBeGreaterThanOrEqual(size);
  expect(box?.height).toBeGreaterThanOrEqual(size);
}

async function stubStableOrderbook(page: Page) {
  await page.route("**/api/markets/realtime/orderbook?*", async (route) => {
    const code = new URL(route.request().url()).searchParams.get("codes")?.split(",")[0] ?? "";
    await route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        source: "e2e-stable-orderbook",
        orderbooks: [{
          stock_code: code,
          market: "J",
          ask_prices: [70_100, 70_200],
          ask_volumes: [10, 20],
          bid_prices: [70_000, 69_900],
          bid_volumes: [30, 40],
          total_ask_volume: 30,
          total_bid_volume: 70,
          hotime: "100000",
          tz: "Asia/Seoul",
          date: "20260824",
          recv_ts: Date.now(),
          present: true,
        }],
      }),
    });
  });
  await page.route("**/api/markets/realtime/orderbook-stream?*", (route) => route.abort());
}

async function stubDomesticOrders(page: Page, orders: object[]) {
  let writes = 0;
  const capability = {
    broker: "kis",
    broker_capabilities: brokerCapabilities("kis"),
    profile: "prod",
    stock_code: "005930",
    action: "BUY",
    routing_mode: "sor_supported",
    allowed_venues: ["SOR"],
    default_venue: "SOR",
    nxt_membership: "Listed",
    market_trading_date: "2026-09-07",
    confirmation_scope_id: "n13-fixture-scope",
    basis: "confirmed",
    calendar_state: "KnownOpen",
    capability_revision: "n13-fixture-revision",
  };
  await page.route("**/api/auth/status", (route) => route.fulfill({
    status: 200,
    contentType: "application/json",
    body: JSON.stringify({ authenticated: true, mode: "prod", hts_id: "e2e", cooldown_remaining: 0 }),
  }));
  await page.route("**/api/domestic-stock/order/pending", (route) => route.fulfill({
    status: 200,
    contentType: "application/json",
    body: JSON.stringify({ status: "success", data: { orders, total_count: orders.length } }),
  }));
  await page.route("**/api/domestic-stock/order/history?*", (route) => route.fulfill({
    status: 200,
    contentType: "application/json",
    body: JSON.stringify({ status: "success", data: { orders: [], total_count: 0, filled_count: 0, open_count: 0, cancelled_count: 0 } }),
  }));
  await page.route("**/api/domestic-stock/order/capability?*", (route) => route.fulfill({
    status: 200,
    contentType: "application/json",
    body: JSON.stringify(capability),
  }));
  await page.route("**/api/domestic-stock/order/preview", (route) => {
    const request = route.request().postDataJSON() as { price: number };
    return route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({
        capability,
        capability_revision: capability.capability_revision,
        resolved_venue: "SOR",
        resolved_order_type_code: "00",
        resolved_order_type_label: "지정가",
        normalized_price: request.price,
        blocked: false,
      }),
    });
  });
  await page.route("**/api/domestic-stock/order/cancel", (route) => {
    writes += 1;
    return route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({ status: "success", success: true, order_no: "E2E-ORDER-1", message: "unexpected write" }),
    });
  });
  return () => writes;
}

test.describe("정식 데스크 모바일 전용 셸", () => {
  test.beforeEach(async ({ isMobile, page }) => {
    await page.route("**/api/execution/live-orders", route => route.fulfill({ json: { enabled: true } }));
    test.skip(!isMobile, "모바일 데스크 계약은 모바일 프로젝트에서만 검증한다.");
  });

  test("국장 홈 워치리스트에서 종목 화면을 열고 브라우저 뒤로가기로 홈에 복귀한다", async ({ page }) => {
    await page.goto(`${gateway}/trading/markets`, { waitUntil: "domcontentloaded" });
    const desk = page.getByTestId("market-desk");
    await expect(desk).toHaveAttribute("data-mobile-screen", "home");
    await expect(page.getByPlaceholder("이름·코드 필터")).toBeVisible();

    const globalRail = page.getByRole("navigation", { name: "전역 주요 화면" });
    await expect(globalRail).toBeVisible();
    await expect(globalRail.locator("[data-nav-id]")).toHaveCount(13);
    await expect(page.locator(".ds-mobile-nav")).toHaveCount(0);

    const originalUrl = page.url();
    await openFirstSymbol(page);
    await expect(desk).toHaveAttribute("data-mobile-screen", "symbol");
    await expect(page).toHaveURL(originalUrl);
    await expectDeskChartHeight(page);

    for (const label of ["정규장", "NXT", "통합"]) {
      const session = page.getByRole("tab", { name: label, exact: true });
      await expect(session).toBeVisible();
      await expectTargetAtLeast(session, 44);
    }
    await expect.poll(() => page.locator(".ds-desk-mobile-sessions").evaluate((element) => element.scrollWidth - element.clientWidth)).toBeLessThanOrEqual(1);

    await page.getByRole("button", { name: "더보기", exact: true }).click();
    const more = page.getByRole("dialog", { name: "추가 종목 탭" });
    for (const label of ["종목수급", "정보", "커뮤니티", "계좌"]) {
      await expect(more.getByRole("button", { name: label, exact: true })).toBeVisible();
    }
    await more.getByRole("button", { name: "정보", exact: true }).click();
    await expect(more).toBeHidden();
    await expect(page.locator("[data-mobile-desk-tab='info']")).toBeVisible();
    const mobileWideTable = page.locator(".ds-desk-mobile-info .ds-table-tall").first();
    await expect(mobileWideTable).toHaveCSS("overflow-x", "auto");
    await expect.poll(() => mobileWideTable.evaluate((element) => element.scrollWidth - element.clientWidth)).toBeGreaterThan(0);
    await expectNoPageOverflow(page);

    const cta = page.getByTestId("desk-mobile-cta");
    const ctaBox = await cta.boundingBox();
    const viewport = page.viewportSize();
    expect(ctaBox).not.toBeNull();
    expect(viewport).not.toBeNull();
    if (ctaBox && viewport) {
      expect(ctaBox.y + ctaBox.height).toBeLessThanOrEqual(viewport.height + 1);
    }

    await page.goBack();
    await expect(desk).toHaveAttribute("data-mobile-screen", "home");
    await expect(page).toHaveURL(originalUrl);

    await openFirstSymbol(page);
    await globalRail.getByRole("link", { name: "지수", exact: true }).click();
    await expect(page).toHaveURL(/\/trading\/markets\/indices$/);
    await page.goBack();
    await expect(page).toHaveURL(originalUrl);
    await expect(desk).toHaveAttribute("data-mobile-screen", "home");

    await expectNoPageOverflow(page);
  });

  test("미장 서버 세션 권위와 차트가 스크롤 없는 상태 영역 안에 보인다", async ({ page }) => {
    await page.goto(`${gateway}/trading/markets/overseas-stock`, { waitUntil: "domcontentloaded" });
    await expect(page.getByTestId("market-desk")).toHaveAttribute("data-market", "us");
    await openFirstSymbol(page);
    await expectDeskChartHeight(page);

    const authority = page.locator(".ds-desk-mobile-sessions [data-desk-us-authority-state]");
    await expect(authority).toBeVisible();
    await expect(authority).toContainText(/^(현재 세션 확인 불가|현재 .+|장 마감|현재 세션 미확인)$/);
    await expect.poll(() => page.locator(".ds-desk-mobile-sessions").evaluate((element) => element.scrollWidth - element.clientWidth)).toBeLessThanOrEqual(1);
    await expectNoPageOverflow(page);
  });

  test("모바일 분봉 첫 요청은 데스크톱과 같은 20,000봉 깊이를 유지한다", async ({ page }) => {
    await page.route("**/auth/status", route => new URL(route.request().url()).pathname === "/auth/status"
      ? route.fulfill({ json: { configured: true, authenticated: true, time_anchor: { anchor_id: "a".repeat(32), server_ms: Date.now() } } }) : route.fallback());
    await page.route("**/api/markets/realtime/minute-candles/cancel", route => route.fulfill({ json: { state: "cancelled", gate_closed: true, core_ack: true } }));
    const minuteRequests: string[] = [];
    page.on("request", (request) => {
      if (
        request.url().includes("/api/markets/realtime/minute-candles/") &&
        new URL(request.url()).searchParams.get("period") === "1m"
      ) {
        minuteRequests.push(request.url());
      }
    });
    await page.goto(`${gateway}/trading/markets`, { waitUntil: "domcontentloaded" });
    await openFirstSymbol(page);
    const requestPromise = page.waitForRequest((request) =>
      request.url().includes("/api/markets/realtime/minute-candles/") &&
      new URL(request.url()).searchParams.get("period") === "1m",
    );
    await page.locator('[data-desk-timeframe-option="1m"]').click();
    const request = await requestPromise;
    expect(new URL(request.url()).searchParams.get("limit")).toBe("20000");
    await page.waitForTimeout(300);
    const beforeResize = minuteRequests.length;
    await page.setViewportSize({ width: 901, height: 412 });
    await page.waitForTimeout(500);
    await page.setViewportSize({ width: 412, height: 839 });
    await page.waitForTimeout(700);
    expect(minuteRequests).toHaveLength(beforeResize);
  });

  test("CTA와 전역 레일이 겹치지 않고 기본 주문 티켓은 사유를 보이며 제출을 차단한다", async ({ page }) => {
    await page.goto(`${gateway}/trading/markets`, { waitUntil: "domcontentloaded" });
    await openFirstSymbol(page);

    const cta = page.getByTestId("desk-mobile-cta");
    const nav = page.getByTestId("global-nav-rail");
    const ctaBox = await cta.boundingBox();
    const navBox = await nav.boundingBox();
    const viewport = page.viewportSize();
    expect(ctaBox).not.toBeNull();
    expect(navBox).not.toBeNull();
    expect(viewport).not.toBeNull();
    if (ctaBox && navBox && viewport) {
      expect(navBox.y + navBox.height).toBeLessThanOrEqual(ctaBox.y + 1);
      expect(ctaBox.y + ctaBox.height).toBeLessThanOrEqual(viewport.height + 1);
    }
    for (const label of ["매도", "매수"]) await expectTargetAtLeast(cta.getByRole("button", { name: label, exact: true }), 44);

    await cta.getByRole("button", { name: "매수", exact: true }).click();
    const ticket = page.getByTestId("desk-mobile-ticket");
    await expect(ticket).toBeVisible();
    const submit = ticket.getByRole("button", { name: "주문 전송", exact: true });
    await expect(submit).toBeDisabled();
    await expect(ticket.getByTestId("desk-submit-reason")).not.toBeEmpty();
    await expectTargetAtLeast(ticket.getByRole("button", { name: "수량 줄이기" }), 44);
    await expectTargetAtLeast(ticket.getByRole("button", { name: "수량 늘리기" }), 44);
    await expect(ticket.getByText(/단축키 B\/S/)).toHaveCount(0);
    await expect(ticket.getByLabel("주문 점검 (전송 안 함)")).toBeVisible();
    const quantityInput = ticket.getByRole("textbox", { name: "수량", exact: true });
    await quantityInput.fill("");
    await expect(ticket.getByLabel("주문 수량 조절").getByText("0주", { exact: true })).toBeVisible();
    await ticket.getByRole("button", { name: "수량 늘리기" }).click();
    await expect(quantityInput).toHaveValue("1");
  });

  test("호가 재탭은 같은 지정가를 다시 주입하고 기존 매도 의도를 유지한다", async ({ page }) => {
    await stubStableOrderbook(page);
    await page.goto(`${gateway}/trading/markets`, { waitUntil: "domcontentloaded" });
    await openFirstSymbol(page);

    const ticket = page.getByTestId("desk-mobile-ticket");
    await page.getByTestId("desk-mobile-cta").getByRole("button", { name: "매도", exact: true }).click();
    await expect(ticket).toBeVisible();
    await expect(ticket.getByRole("button", { name: "매도", exact: true })).toHaveAttribute("style", /var\(--ds-down-soft\)/);
    await ticket.getByRole("dialog", { name: "주문 티켓" }).getByRole("button", { name: "주문 티켓 닫기" }).click();

    await page.getByRole("button", { name: "호가", exact: true }).click();
    const price = page.locator(".ds-ob-price").first();
    await expect(price).toBeVisible();
    const priceBox = await price.locator("xpath=ancestor::tr").boundingBox();
    expect(priceBox?.height).toBeGreaterThanOrEqual(32);
    const clickedPrice = (await price.innerText()).replace(/[^\d]/g, "").replace(/\B(?=(\d{3})+(?!\d))/g, ",");
    await price.click();
    await expect(ticket).toBeVisible();
    await expect(ticket.getByLabel("가격")).toHaveValue(clickedPrice);
    await expect(ticket.getByRole("button", { name: "지정가", exact: true })).toHaveClass(/ds-btn--primary/);
    await expect(ticket.getByRole("button", { name: "매도", exact: true })).toHaveAttribute("style", /var\(--ds-down-soft\)/);

    await ticket.getByLabel("가격").fill("1");
    await ticket.getByRole("dialog", { name: "주문 티켓" }).getByRole("button", { name: "주문 티켓 닫기" }).click();
    await expect(ticket).toBeHidden();
    await price.click();
    await expect(ticket.getByLabel("가격")).toHaveValue(clickedPrice);
    await expectNoPageOverflow(page);
  });

  test("고정 미체결 1행은 정정·취소 확인 시트에서 돌아가며 쓰기를 만들지 않는다", async ({ page }) => {
    const writeCount = await stubDomesticOrders(page, [{
      order_no: "E2E-ORDER-1",
      order_venue: "KRX",
      org_no: "E2E-ORG-1",
      stock_code: "005930",
      stock_name: "삼성전자",
      order_type: "매수",
      order_qty: 3,
      order_price: 70_000,
      filled_qty: 1,
      unfilled_qty: 2,
      order_time: "101530",
    }]);
    await page.goto(`${gateway}/trading/markets`, { waitUntil: "domcontentloaded" });
    await openFirstSymbol(page);
    await page.getByTestId("desk-mobile-cta").getByRole("button", { name: "매수", exact: true }).click();
    const ticket = page.getByTestId("desk-mobile-ticket");
    await ticket.getByLabel("실전 주문 동의").check();
    await ticket.getByRole("dialog", { name: "주문 티켓" }).getByRole("button", { name: "주문 티켓 닫기" }).click();
    await page.getByRole("button", { name: "주문", exact: true }).click();

    const cancel = page.getByRole("button", { name: "취소", exact: true });
    const modify = page.getByRole("button", { name: "정정", exact: true });
    await expect(cancel).toBeEnabled();
    await expect(modify).toBeEnabled();

    await cancel.click();
    const cancelSheet = page.getByRole("dialog", { name: "주문 취소 확인" });
    await expect(cancelSheet).toContainText("E2E-ORDER-1");
    await cancelSheet.getByRole("button", { name: "돌아가기", exact: true }).click();
    await expect(cancelSheet).toBeHidden();
    expect(writeCount()).toBe(0);

    await modify.click();
    await page.getByRole("button", { name: "확인", exact: true }).click();
    const modifySheet = page.getByRole("dialog", { name: "주문 정정 확인" });
    await expect(modifySheet).toContainText("원주문 · 005930");
    await modifySheet.getByRole("button", { name: "돌아가기", exact: true }).click();
    await expect(modifySheet).toBeHidden();
    expect(writeCount()).toBe(0);
  });

  test("주문 탭은 미체결 0건을 빈 상태로 표시한다", async ({ page }) => {
    const writeCount = await stubDomesticOrders(page, []);
    await page.goto(`${gateway}/trading/markets`, { waitUntil: "domcontentloaded" });
    await openFirstSymbol(page);
    await page.getByRole("button", { name: "주문", exact: true }).click();
    await expect(page.getByText("미체결 주문이 없습니다.", { exact: true })).toBeVisible();
    expect(writeCount()).toBe(0);
  });

  test("차트 확대는 히스토리 뒤로가기로 닫히고 열린 동안 본문과 전역 레일을 가린다", async ({ page }) => {
    await page.goto(`${gateway}/trading/markets`, { waitUntil: "domcontentloaded" });
    await openFirstSymbol(page);
    await page.getByRole("button", { name: "확대", exact: true }).click();
    await expect(page.locator(".ds-desk-mobile-chart.is-fullscreen")).toBeVisible();
    await expect(page.getByTestId("global-nav-rail")).toBeHidden();
    await expect.poll(() => page.evaluate(() => document.body.style.overflow)).toBe("hidden");
    await page.goBack();
    await expect(page.locator(".ds-desk-mobile-chart.is-fullscreen")).toHaveCount(0);
  });

  test("dry-run 주문 전송 검증은 명시적 opt-in에서만 실행하고 실전 보호 헤더를 보내지 않는다", async ({ page }) => {
    test.skip(process.env.DESK_ORDER_DRY_E2E !== "1", "주문 쓰기 경로는 명시적 dry-run opt-in에서만 검증한다.");
    await stubDomesticOrders(page, []);
    let confirmLiveHeader: string | undefined;
    await page.route("**/api/domestic-stock/account/buyable/**", async (route) => {
      await route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ status: "success", message: "E2E dry-run buyable", data: { amount: 100_000_000, quantity: 100 } }) });
    });
    await page.route("**/api/domestic-stock/order/execute", async (route) => {
      confirmLiveHeader = route.request().headers()["x-confirm-live"];
      await route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ status: "success", dry_run: true, message: "dry-run", logs: [] }) });
    });
    await page.goto(`${gateway}/trading/markets`, { waitUntil: "domcontentloaded" });
    await openFirstSymbol(page);
    await page.getByTestId("desk-mobile-cta").getByRole("button", { name: "매수", exact: true }).click();
    const ticket = page.getByTestId("desk-mobile-ticket");
    await ticket.getByLabel("주문 점검 (전송 안 함)").check();
    const submit = ticket.getByRole("button", { name: "주문 점검", exact: true });
    await expect(submit).toBeEnabled();
    await submit.click();
    await expect(ticket.getByText(/주문 점검 완료/)).toBeVisible();
    expect(confirmLiveHeader).toBeUndefined();
  });

  test("미장 주간주문 dry-run 본문은 조회 코드가 아닌 NASD 주문 코드를 보낸다", async ({ page }) => {
    test.skip(process.env.DESK_ORDER_DRY_E2E !== "1", "주문 쓰기 경로는 명시적 dry-run opt-in에서만 검증한다.");
    const now = new Date("2026-08-24T02:00:00Z"); // 월 11:00 KST / 일 22:00 ET → 월요일 주간주문
    await page.clock.setFixedTime(now);

    const capability = { broker: "kis", profile: "prod", broker_capabilities: brokerCapabilities("kis") };
    await page.route("**/api/domestic-stock/order/capability?*", (route) => route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify(capability),
    }));
    await page.route("**/api/domestic-stock/order/preview", (route) => {
      const request = route.request().postDataJSON() as { price: number; requested_venue: string };
      return route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({ capability, capability_revision: "e2e-us-daytime-revision", resolved_venue: request.requested_venue, resolved_order_type_code: "00", resolved_order_type_label: "지정가", normalized_price: request.price, blocked: false }),
      });
    });
    await page.route("**/api/markets/overseas/session-authority?*", (route) => {
      const asOf = Math.floor(now.getTime() / 1000);
      return route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({ schema_version: 1, market: "us", exchange: "NAS", state: "open", reason: "mock_daytime", as_of: asOf, valid_until: asOf + 30, active_session: "daytime", trading_date: "2026-08-24", session_start_ts: asOf - 60, calendar_state: "confirmed_open", basis: "confirmed", slot_generation: "a".repeat(64), calendar_generation: "b".repeat(64), authority_generation: "c".repeat(64) }),
      });
    });
    await page.route("**/api/auth/status", (route) => route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({ authenticated: true, mode: "prod", hts_id: "e2e", cooldown_remaining: 0 }),
    }));
    await page.route("**/api/markets/watchlists/overseas", (route) => route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({ status: "success", data: { market: "overseas", configured: true, count: 1, entries: [{ symbol: "AAPL", name: "Apple", exchange: "NAS" }] } }),
    }));
    await page.route("**/api/markets/realtime/prices?*", (route) => route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({ source: "e2e", quotes: [{ code: "AAPL", market: "82", price: 225, change: 1, change_pct: 0.45, trade_volume: 1, acc_volume: 100, open: 224, high: 226, low: 223, session: "daytime", session_code: "daytime", date: "20260823", trade_time: "220000", tz: "America/New_York", recv_ts: now.getTime(), present: true }] }),
    }));
    await page.route("**/api/domestic-stock/account/info", (route) => route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({ status: "success", data: { account_no: "1234****", account_no_full: "12345678-01", prod_code: "01", provider: "kis", provider_display: "한국투자증권" } }),
    }));
    await page.route("**/api/overseas-stock/account/inquire-balance?*", (route) => route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({ rt_cd: "0", output1: [], output2: {} }),
    }));
    await page.route("**/api/overseas-stock/capabilities?*", (route) => route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({ broker: "kis", overseas: true, reservation: true, policy: { enabled: true, verification: "verified", note: "E2E KIS 주간주문" }, session: "daytime", sessions: {} }),
    }));
    await page.route("**/api/overseas-stock/quote/search-info?*", (route) => route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({ rt_cd: "0", output: { prdt_name: "Apple", ovrs_excg_cd: "NAS", prdt_type_cd_2: "512", dtm_tr_psbl_yn: "Y" } }),
    }));
    await page.route("**/api/overseas-stock/quote/countries-holiday?*", (route) => route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({ rt_cd: "0", output: [{ prdt_type_cd: "512", tr_mket_cd: "NAS" }] }),
    }));
    await page.route("**/api/overseas-stock/account/inquire-psamount?*", (route) => route.fulfill({
      status: 200,
      contentType: "application/json",
      body: JSON.stringify({ rt_cd: "0", output: { tr_crcy_cd: "USD", ovrs_ord_psbl_amt: "100000", max_ord_psbl_qty: "100" } }),
    }));

    let orderBody: Record<string, unknown> | null = null;
    let confirmLiveHeader: string | undefined;
    await page.route("**/api/overseas-stock/order/daytime-order", async (route) => {
      orderBody = route.request().postDataJSON() as Record<string, unknown>;
      confirmLiveHeader = route.request().headers()["x-confirm-live"];
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({ status: "success", dry_run: true, message: "dry-run" }),
      });
    });

    await page.goto(`${gateway}/trading/markets/overseas-stock`, { waitUntil: "domcontentloaded" });
    await openFirstSymbol(page);
    await page.getByTestId("desk-mobile-cta").getByRole("button", { name: "매수", exact: true }).click();
    const ticket = page.getByTestId("desk-mobile-ticket");
    await expect(ticket.getByText(/미국 주간주문/).first()).toBeVisible();
    await ticket.getByLabel("주문 점검 (전송 안 함)").check();
    const submit = ticket.getByRole("button", { name: "주문 점검", exact: true });
    await expect(submit).toBeEnabled();
    await submit.click();
    await expect(ticket.getByText(/주문 점검 완료/)).toBeVisible();
    expect(orderBody).toMatchObject({ OVRS_EXCG_CD: "NASD", PDNO: "AAPL", dry_run: true });
    expect(confirmLiveHeader).toBeUndefined();
  });
});

test("U10 모바일 실제 단일가 문구·20행·32px·scroll delta", async ({ page, isMobile }, testInfo) => {
  test.skip(!isMobile, "mobile geometry");
  for (const phase of ["opening_auction", "closing_auction"] as const) {
    await installAuctionFixture(page, phase);
    await page.goto(`${gateway}/trading/markets`, { waitUntil: "domcontentloaded" });
    await openFirstSymbol(page);
    await expect(page.locator("[data-auction-note]")).toHaveText(phase === "opening_auction" ? "시가 단일가 접수 중" : "종가 단일가 접수 중");
    const measurement = await measureAuctionBook(page, true);
    await expectNoPageOverflow(page);
    await testInfo.attach(`auction-${phase}`, { body: JSON.stringify(measurement), contentType: "application/json" });
  }
});


test("WTS-FIX2 미장 모바일 도구줄과 백테스트 메뉴를 조작한다", async ({ page, isMobile }) => {
  test.skip(!isMobile, "모바일 상세 화면 검증");
  await page.setViewportSize({ width: 390, height: 1100 });
  await page.goto(`${gateway}/trading/markets/overseas-stock`, { waitUntil: "domcontentloaded" });
  await openFirstSymbol(page);
  for (const period of ["D", "W", "M", "Y"]) {
    const button = page.locator(`[data-desk-timeframe-option="${period}"]`);
    await expect(button).toBeVisible();
    const box = await button.boundingBox();
    expect(box!.x).toBeGreaterThanOrEqual(0);
    expect(box!.x + box!.width).toBeLessThanOrEqual(390);
    await button.click();
  }
  const bars = page.getByRole("spinbutton", { name: "최근 N봉만 표시" });
  await expect(bars).toBeVisible();
  await bars.fill("30");
  await bars.press("Enter");
  await expectNoPageOverflow(page);
  const link = page.getByRole("link", { name: "백테스트", exact: true });
  await expect(link).toHaveAttribute("href", BACKTEST_URL);
  await page.screenshot({ path: process.env.WTS_CHART_MOBILE_SHOT ?? "test-results/wts-fix2-chart-mobile.png" });
  await page.route(BACKTEST_URL, route => route.fulfill({
    contentType: "text/html", body: "<html lang='ko'><body>백테스트 연결 확인</body></html>",
  }));
  await link.click();
  await expect(page).toHaveURL(BACKTEST_URL);
});
