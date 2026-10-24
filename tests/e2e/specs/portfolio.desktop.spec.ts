/**
 * U2 포트폴리오 E2E.
 *
 * 페이지 진입의 snapshots→overview는 무토큰으로 자동 실행하며 fixture 밖의
 * broker endpoint나 주문 endpoint에는 닿지 않는다. 일별 capture는 서버가
 * 자동으로 수행하므로 페이지에서 operator 토큰이나 capture 호출을 만들지 않는다.
 */
import { mkdirSync } from "node:fs";
import path from "node:path";
import { expect, test } from "../support/n13-offline";

const gateway = process.env.WEB_GATEWAY_URL ?? "http://127.0.0.1:8080";
const pageUrl = `${gateway}/trading/portfolio`;

const pageDTO = {
  schema_version: 2,
  as_of: "2026-09-02T20:10:30Z",
  next_refresh_at: "2026-09-02T20:11:00Z",
  stale: false,
  holdings: [
    { broker: "kiwoom", broker_label: "키움증권", account_ref: "acct_fixture_kiwoom", market: "kr", symbol: "005930", name: "삼성전자", exchange: "", currency: "KRW", quantity: 10, average_price: 70000, current_price: 79000, evaluation_amount: 790000, profit_loss: 90000, unrealized_price_return_pct: 12.8571, return_unavailable: "" },
    { broker: "kis", broker_label: "한국투자증권", account_ref: "acct_fixture_kis", market: "us", symbol: "AAPL", name: "Apple", exchange: "NASD", currency: "USD", quantity: 2, average_price: 200, current_price: 250, evaluation_amount: 500, profit_loss: 100, unrealized_price_return_pct: 25, return_unavailable: "" },
  ],
  valuations: [
    { broker: "kiwoom", broker_label: "키움증권", account_ref: "acct_fixture_kiwoom", nav_krw: 1790000, status: "complete", holding_count: 1, return_adjustment: "adjusted" },
    { broker: "kis", broker_label: "한국투자증권", account_ref: "acct_fixture_kis", nav_krw: 691250, status: "complete", holding_count: 1, return_adjustment: "unadjusted" },
  ],
  twr: [
    {
      broker: "kiwoom",
      account_ref: "acct_fixture_kiwoom",
      points: [
        { date: "2026-08-31", daily_return_pct: null, cumulative_return_pct: 0, status: "unavailable", adjusted: true, reason: "no_prior_snapshot" },
        { date: "2026-09-01", daily_return_pct: 2.94, cumulative_return_pct: 2.94, status: "available", adjusted: true, reason: "" },
        { date: "2026-09-02", daily_return_pct: 2.29, cumulative_return_pct: 5.29, status: "available", adjusted: true, reason: "" },
      ],
    },
    { broker: "kis", account_ref: "acct_fixture_kis", points: [] },
  ],
  period_returns_pct: { one_day: 2.29, one_month: null, ytd: null, all: 5.29 },
  broker_errors: [],
};

test.describe("U2 보유종목·TWR", () => {
  test.beforeEach(async ({ isMobile }) => {
    test.skip(Boolean(isMobile), "포트폴리오 desktop 화면 계약은 모바일 프로젝트에서 건너뛴다.");
  });

  test("진입 즉시 무토큰 캐시·잔고를 읽고 일별 자동 기록 상태를 표시한다", async ({ page }, testInfo) => {
    let snapshotsCalls = 0;
    let overviewCalls = 0;
    let performanceCalls = 0;
    let operatorCalls = 0;
    let krStreamCalls = 0;
    let usStreamCalls = 0;
    await page.route("**/api/portfolio/public-performance", async (route) => {
      expect(route.request().headers().authorization).toBeUndefined();
      await route.fulfill({
        status: 200,
        contentType: "application/json",
        body: JSON.stringify({ schema_version: 2, as_of_date: "2026-09-02", status: "available", curve: [{ date: "2026-09-01", cumulative_return_pct: 0 }, { date: "2026-09-02", cumulative_return_pct: 1.25 }], period_returns_pct: { one_day: 1.25, one_month: null, ytd: null, all: 1.25 } }),
      });
    });
    await page.route("**/api/portfolio/snapshots", async (route) => {
      snapshotsCalls += 1;
      expect(route.request().headers().authorization).toBeUndefined();
      await route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ status: "success", tr_id: "PORTFOLIO-PAGE", data: { ...pageDTO, stale: true }, warnings: [] }) });
    });
    await page.route("**/api/portfolio/overview", async (route) => {
      overviewCalls += 1;
      expect(route.request().headers().authorization).toBeUndefined();
      await route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ status: "success", tr_id: "PORTFOLIO-PAGE", data: pageDTO, warnings: [] }) });
    });
    await page.route("**/api/portfolio/performance", async (route) => {
      performanceCalls += 1;
      expect(route.request().headers().authorization).toBeUndefined();
      await route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({ status: "success", tr_id: "PORTFOLIO-PAGE", data: pageDTO, warnings: [] }) });
    });
    await page.route("**/api/system/ops/challenges", async (route) => {
      operatorCalls += 1;
      await route.fulfill({ status: 403, contentType: "application/json", body: "{}" });
    });
    await page.route("**/api/portfolio/snapshots/capture", async (route) => {
      operatorCalls += 1;
      await route.fulfill({ status: 403, contentType: "application/json", body: "{}" });
    });
    await page.route("**/api/markets/overseas/session-authority?*", async (route) => {
      const asOf = Math.floor(Date.now() / 1000);
      await route.fulfill({ status: 200, contentType: "application/json", body: JSON.stringify({
        schema_version: 1, market: "us", exchange: "NAS", state: "open", reason: "fixture_regular",
        as_of: asOf, valid_until: asOf + 30, active_session: "regular", trading_date: "2026-09-02",
        session_start_ts: asOf - 60, calendar_state: "confirmed_open", basis: "confirmed",
        slot_generation: "a".repeat(64), calendar_generation: "b".repeat(64), authority_generation: "c".repeat(64),
      }) });
    });
    await page.route("**/api/markets/realtime/stream?*", async (route) => {
      const url = new URL(route.request().url());
      const domestic = url.searchParams.has("market");
      if (domestic) krStreamCalls += 1;
      else usStreamCalls += 1;
      const frame = domestic
        ? { code: "005930", feed_mode: "unified", price: 80000, change: 1000, change_pct: 1.26, trade_volume: 1, acc_volume: 100, trade_time: "130000", recv_ts: 1 }
        : { code: "AAPL", feed_mode: "unified", price: 252, change: 2, change_pct: 0.8, trade_volume: 1, acc_volume: 100, trade_time: "100000", session_code: "regular", tz: "America/New_York", date: "20260902", recv_ts: 1 };
      await route.fulfill({ status: 200, contentType: "text/event-stream", body: `data: ${JSON.stringify(frame)}\n\n` });
    });
    await page.goto(pageUrl, { waitUntil: "networkidle" });
    await expect.poll(() => snapshotsCalls).toBe(1);
    await expect.poll(() => overviewCalls).toBe(1);
    await expect(page.getByText("삼성전자", { exact: false })).toBeVisible();
    await expect(page.getByText("Apple", { exact: false })).toBeVisible();
    await expect(page.getByTestId("portfolio-twr-chart")).toBeVisible();
    await expect(page.getByTestId("portfolio-freshness")).toContainText("2026-09-03 05:10 KST");
    await expect(page.getByTestId("portfolio-automatic-capture")).toContainText("조회 완료 2계좌");
    await expect(page.getByTestId("portfolio-automatic-capture")).toContainText("수익률 기록 · 기록 확인 필요");
    await expect(page.getByTestId("portfolio-public-return-chart")).toBeVisible();
    await expect(page.getByLabel("Operator token")).toHaveCount(0);
    await expect(page.getByText("실전", { exact: true }).first()).toBeVisible();
    await expect(page.getByTestId("portfolio-holding-row")).toHaveCount(2);
    await expect(page.getByTestId("portfolio-twr-chart")).toBeVisible();

    expect(snapshotsCalls).toBe(1);
    expect(overviewCalls).toBe(1);
    await expect.poll(() => krStreamCalls).toBeGreaterThan(0);
    await expect.poll(() => usStreamCalls).toBeGreaterThan(0);
    expect(operatorCalls).toBe(0);
    expect(performanceCalls).toBe(0);

    const output = path.resolve("test-results/u2-portfolio");
    mkdirSync(output, { recursive: true });
    await page.screenshot({ path: path.join(output, `${testInfo.project.name}-portfolio.png`), fullPage: false });
  });
});
