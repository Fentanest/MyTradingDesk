/**
 * 당일 봉 N0 실제 브라우저 회귀.
 * 결론: 브라우저 시계가 UTC 날짜 경계를 넘어도 서버가 지목한 거래일/상태만
 * 표시하고, 미장 D의 ET 16:00~20:00 provisional과 official_regular 축을 그대로 보인다.
 * 미장 기간봉은 서버 세션 권위 아래 기간별 HTTP 배열을 본다.
 * 기각: 브라우저 local today 신설, W/M/Y→D 재조회, 세션별 기간봉 캐시.
 */
import { expect, test, type Page } from "../support/authenticated";

const gateway = process.env.WEB_GATEWAY_URL ?? "http://127.0.0.1:8080";
const fixedNow = new Date("2026-09-03T21:30:00Z"); // 17:30 ET, provisional D
const september2 = Date.parse("2026-09-02T00:00:00Z") / 1000;
const september3 = Date.parse("2026-09-03T00:00:00Z") / 1000;

const json = (body: unknown) => ({
  status: 200,
  contentType: "application/json",
  body: JSON.stringify(body),
});

async function installFixedMarketResponses(page: Page, chartPeriods: string[]) {
  // 모든 API를 먼저 무해한 응답으로 봉쇄하고, 아래 시세 fixture만 더 구체적인
  // handler로 덮는다. 실제 게이트웨이·브로커·계좌·주문 경로는 이 테스트에서 0회다.
  await page.route("**/api/**", async (route) => {
    await route.fulfill(json({ status: "success", data: {} }));
  });
  // Current desk resolves the actual exchange from the symbol catalog.
  await page.route("**/api/symbols/overseas/search?*", route => route.fulfill(json({ items: [{ symbol: "AAPL", name: "Apple", exchange: "NAS" }] })));
  await page.route("**/api/markets/watchlists/overseas", async (route) => {
    await route.fulfill(json({
      status: "success",
      data: {
        market: "overseas",
        configured: true,
        count: 1,
        entries: [{ symbol: "AAPL", name: "Apple", exchange: "NAS" }],
      },
    }));
  });
  await page.route("**/api/markets/realtime/prices?*", async (route) => {
    await route.fulfill(json({
      source: "ls",
      quotes: [{
        code: "AAPL",
        market: "US",
        price: 105,
        change: 1,
        change_pct: 0.96,
        trade_volume: 10,
        acc_volume: 1_234,
        open: 100,
        high: 110,
        low: 99,
        session: "regular",
        recv_ts: fixedNow.getTime(),
        present: true,
      }],
    }));
  });
  await page.route("**/api/markets/overseas/candles/*", async (route) => {
    const requestUrl = new URL(route.request().url());
    const period = requestUrl.searchParams.get("period") ?? "D";
    chartPeriods.push(period);
    const seeded = period === "D";
    await route.fulfill(json({
      source: seeded ? "store+quote_seed" : "store+live",
      symbol: "AAPL",
      exchange: "NAS",
      exchcd: "82",
      period,
      timezone: "America/New_York",
      session: "all",
      session_counts: {},
      session_exact: true,
      bar_labeling: "interval_start",
      total_count: 2,
      truncated: false,
      stale: false,
      error: "",
      live_error: "",
      empty_reason: "",
      count: 2,
      current_bar_state: seeded ? "seeded" : "present",
      current_bar_ts: september3,
      expected_bucket: "2026-09-03",
      state_as_of: fixedNow.toISOString(),
      retry_at: "2026-09-04T00:00:00Z",
      current_bar_source: seeded ? "quote_seed" : "ls_g3204",
      trading_date: "2026-09-03",
      expected_source_axis: "official_regular",
      live_leg_outcome: seeded ? "no_row" : "bars",
      live_leg_rows: seeded ? 0 : 1,
      skipped_reason: "",
      provider_error_class: "",
      provider_error_message: "",
      current_bar_finality: seeded ? "provisional" : "forming",
      cache: {
        expires_at: Math.floor(fixedNow.getTime() / 1000) + 600,
        client_ttl_sec: 600,
      },
      candles: [
        {
          ts: september2,
          local_date: "20260902",
          local_time: "",
          trading_date: "2026-09-02",
          session: "",
          o: 98,
          h: 103,
          l: 97,
          c: 101,
          v: 1_000,
          amount: 100_000,
        },
        {
          ts: september3,
          local_date: "20260903",
          local_time: "",
          trading_date: "2026-09-03",
          session: "",
          o: 100,
          h: 110,
          l: 99,
          c: 105,
          v: 1_234,
          amount: 130_000,
          ...(seeded ? { origin: "quote_seed" } : {}),
        },
      ],
    }));
  });
}

test.describe("당일 봉 N0", () => {
  test.beforeEach(async ({ isMobile }) => {
    test.skip(Boolean(isMobile), "데스크톱 차트 계약은 모바일 프로젝트에서 건너뛴다.");
  });

  test("고정 시각·응답 interception에서 서버 거래일과 기간봉을 유지한다", async ({
    page,
  }) => {
    await page.clock.setFixedTime(fixedNow);
    const chartPeriods: string[] = [];
    await installFixedMarketResponses(page, chartPeriods);

    await page.goto(`${gateway}/trading/markets/overseas-stock`, {
      waitUntil: "domcontentloaded",
    });
    await expect(page.locator('[data-desk-selected-code="AAPL"]')).toBeVisible();

    const chart = page.locator('[data-desk-chart-code="AAPL"]');
    await expect(chart).toHaveAttribute("data-desk-chart-count", "2");
    await expect(chart).toHaveAttribute("data-desk-chart-from", String(september2));
    await expect(chart).toHaveAttribute("data-desk-chart-to", String(september3));
    await expect(chart).toHaveAttribute("data-desk-chart-latest", String(september3));
    await expect(chart).toHaveAttribute("data-desk-current-bar-state", "seeded");
    await expect(chart).toHaveAttribute("data-desk-current-bar-finality", "provisional");
    await expect(chart).toHaveAttribute("data-desk-live-leg-outcome", "no_row");
    await expect(chart).toHaveAttribute("data-desk-expected-source-axis", "official_regular");
    await expect(page.locator("[data-desk-chart-seeded]")).toContainText("잠정 시세");
    await expect(page.locator("[data-desk-chart-provisional]")).toContainText("ET 20:00 확정");

    await expect(page.locator("[data-desk-us-authority-state]")).toBeVisible();
    for (const timeframe of ["D", "W", "M", "Y"]) {
      await page.locator(`[data-desk-timeframe-option="${timeframe}"]`).click();
      await expect(chart).toHaveAttribute("data-desk-chart-timeframe", timeframe);
      await expect(chart).toHaveAttribute("data-desk-chart-count", "2");
      await expect(chart).toHaveAttribute("data-desk-chart-from", String(september2));
      await expect(chart).toHaveAttribute("data-desk-chart-to", String(september3));
      await expect(chart).toHaveAttribute("data-desk-chart-latest", String(september3));
    }

    expect(chartPeriods.filter((period) => period === "D")).toHaveLength(1);
    expect(chartPeriods.filter((period) => ["W", "M", "Y"].includes(period))).toEqual([
      "W",
      "M",
      "Y",
    ]);
  });
});
