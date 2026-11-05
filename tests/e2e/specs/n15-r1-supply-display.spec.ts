/** N15-R1 browser acceptance with synthetic gateway DTOs and no backend. */
import { readFileSync } from "node:fs";
import path from "node:path";
import { expect, test, type Page } from "../support/authenticated";

test.use({ launchOptions: { executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH } });

const gateway = process.env.WEB_GATEWAY_URL ?? "http://127.0.0.1:13141";
const hash = (c: string) => c.repeat(64);
const revision = "n15-r1-browser-revision";
const et = (day: string, time: string) => Date.parse(`${day}T${time}-04:00`) / 1000;
const boundary = et("2026-08-06", "19:59:00");
const tail = et("2026-08-07", "04:00:00");
const asOf = et("2026-08-07", "04:05:00");
const json = (body: unknown) => ({ status: 200, contentType: "application/json", body: JSON.stringify(body) });

// The common fallback prevents any unmocked API request from reaching the proxy target.
async function isolate(page: Page, serverMs: number) {
  // Controlled minute reads require the server time anchor from /auth/status.
  // Keep it on this scenario's synthetic clock; the generic login stub has none.
  await page.route("**/auth/status", route => {
    if (new URL(route.request().url()).pathname !== "/auth/status") return route.fallback();
    return route.fulfill(json({ configured: true, authenticated: true,
      time_anchor: { anchor_id: "a".repeat(32), server_ms: serverMs } }));
  });
  await page.route("**/api/**", route => route.fulfill(json({ status: "success", data: {} })));
  // Current desk resolves the actual exchange from the symbol catalog.
  await page.route("**/api/symbols/overseas/search?*", route => route.fulfill(json({ items: [{ symbol: "AAPL", name: "Apple", exchange: "NAS" }] })));
  await page.route("**/api/markets/watchlists/overseas*", route => route.fulfill(json({
    status: "success", data: { market: "overseas", configured: true, count: 1,
      entries: [{ symbol: "AAPL", name: "Apple", exchange: "NAS", daytimeExchange: "BAQ",
        orderExchange: "NASD", productTypeCode: "512", sector: "Technology",
        realtimeKey: "AAPL", daytimeRealtimeKey: "RBAQAAPL" }] },
  })));
  await page.route("**/api/markets/watchlists/domestic*", route => route.fulfill(json({
    status: "success", data: { market: "domestic", configured: true, count: 1,
      entries: [{ code: "005930", name: "삼성전자", exchange: "kospi" }] },
  })));
  await page.route("**/api/markets/realtime/prices?*", route => {
    const url = new URL(route.request().url());
    const kr = (url.searchParams.get("codes") ?? "").includes("005930");
    return route.fulfill(json({ source: "n15-r1-synthetic", quotes: [kr
      ? { code: "005930", market: "kospi", feed_mode: url.searchParams.get("market") ?? "UN",
        price: 80000, change: 1000, change_pct: 1.25, trade_volume: 10,
        acc_volume: 1000, turnover: 80000000, open: 79000, high: 81000, low: 78500,
        trade_time: "100000", recv_ts: asOf * 1000, present: true }
      : { code: "AAPL", market: "US", price: 102, change: 2, change_pct: 2,
        trade_volume: 1, acc_volume: 1000, open: 100, high: 103, low: 99,
        session: "premarket", recv_ts: asOf * 1000, present: true }] }));
  });
}

function bar(ts: number, localDate: string, localTime: string) {
  return { ts, ts_end: ts + 60, local_date: localDate, local_time: localTime,
    local_time_end: localTime === "195900" ? "200000" : "040100", trading_date: "2026-08-07",
    session: localTime === "195900" ? "after" : "premarket", o: 100, h: 103, l: 99,
    c: 102, v: 1000, amount: 102000, finality: "final" };
}

function deskChart(period: string, limit: number) {
  const minute = period === "1m";
  const bars = [bar(boundary, "20260806", "195900"), bar(tail, "20260807", "040000")];
  const authority = { schema_version: 1, market: "us", exchange: "NAS", state: "open",
    reason: "verified_open", as_of: asOf, valid_until: asOf + 30, active_session: "premarket",
    trading_date: "2026-08-07", session_start_ts: tail, calendar_state: "confirmed_open",
    basis: "confirmed", slot_generation: hash("c"), calendar_generation: hash("d"),
    authority_generation: hash("e") };
  const supply_windows = [
    { id: "synthetic-after", trading_date: "2026-08-06", start_ts: et("2026-08-06", "18:00:00"),
      end_ts_exclusive: boundary, state: "supply_unavailable", reason: "g3203_preserved_sample_after_supply_gap",
      expected_slots: 119, policy_revision: revision, evidence_sha256: hash("a") },
    { id: "synthetic-daytime", trading_date: "2026-08-07", start_ts: et("2026-08-07", "03:20:00"),
      end_ts_exclusive: tail, state: "supply_unavailable", reason: "g3203_preserved_sample_daytime_supply_gap",
      expected_slots: 40, policy_revision: revision, evidence_sha256: hash("a") },
  ];
  const rows = bars.map((b, i) => ({ ts: b.ts, ts_end: b.ts_end, trading_date: i ? "2026-08-07" : "2026-08-06",
    market_session: i ? "premarket" : null, attribution: i ? "confirmed" : "unconfirmed",
    kind: "own_minute", state: i ? "final" : "unavailable",
    reason: i ? "verified_aggregate" : "attribution_unconfirmed",
    price_basis: i ? "receipt_trade_ohlcv_v1" : null,
    o: i ? 100 : null, h: i ? 103 : null, l: i ? 99 : null, c: i ? 102 : null, v: i ? 1000 : null,
    data_as_of: i ? b.ts_end : null, required_count: i ? 1 : null,
    verified_trade_count: i ? 1 : null, verified_no_trade_count: i ? 0 : null,
    source_generation: i ? "n15-r1-synthetic" : null, evidence_generation: i ? "n15-r1-synthetic" : null,
    origin: "writer_receipt" }));
  const observed_rows = bars.map((b, i) => ({ base_index: i, row_content_generation: hash(i ? "2" : "1"),
    ts: b.ts, ts_end: b.ts_end, market_session: i ? "premarket" : null,
    attribution: i ? "confirmed" : "unconfirmed",
    reason: i ? "raw_source_observation" : "attribution_unconfirmed", native_verified: false, price_basis: null }));
  return { bars, authority, chart: {
    schema_version: 1, view: "desk_all_sessions_v1", state: "available", reason: "verified_aggregate",
    request: { symbol: "AAPL", exchange: "NAS", period, days: 1, to: null, limit,
      include_today: true, session: "all", view: "desk_all_sessions_v1" },
    request_generation: hash("3"), content_generation: hash("4"), as_of: asOf,
    valid_until: asOf + 30, retry_at: null, authority,
    windows: [{ trading_date: "2026-08-06", session: "after", session_start_ts: et("2026-08-06", "16:00:00"),
      end_ts: et("2026-08-06", "20:00:00"), calendar_generation: hash("d"), slot_generation: hash("c") },
      { trading_date: "2026-08-07", session: "daytime", session_start_ts: et("2026-08-06", "20:00:00"),
        end_ts: tail, calendar_generation: hash("d"), slot_generation: hash("c") },
      { trading_date: "2026-08-07", session: "premarket", session_start_ts: tail,
        end_ts: et("2026-08-07", "09:30:00"), calendar_generation: hash("d"), slot_generation: hash("c") }],
    range: { from_ts: boundary, to_ts: tail + 60, observed_to_ts: tail + 60,
      trading_dates: ["2026-08-06", "2026-08-07"] },
    dispatch: "own", generations: { calendar: hash("d"), slot: hash("c"), source: "n15-r1-synthetic",
      evidence: "n15-r1-synthetic", policy: minute ? revision : null },
    rows, observed_rows, supply_windows: minute ? supply_windows : [], forming: null,
    confirmed_session_counts: { premarket: 1 }, unconfirmed_count: 1,
  } };
}

test("N15-R1 두 공급 공백과 정책 밖 미관측, 19:59 원문이 함께 보인다", async ({ page, isMobile }, info) => {
  await page.clock.install({ time: new Date(asOf * 1000) });
  await isolate(page, asOf * 1000);
  await page.route("**/api/markets/overseas/session-authority?*", route => route.fulfill(json(deskChart("1m", 3000).authority)));
  await page.route("**/api/markets/overseas/candles/*", route => {
    const url = new URL(route.request().url());
    const period = url.searchParams.get("period") ?? "D";
    const { bars, chart } = deskChart(period, Number(url.searchParams.get("limit") ?? 3000));
    return route.fulfill(json({ source: "n15-r1-synthetic", symbol: "AAPL", exchange: "NAS", exchcd: "82",
      period, timezone: "America/New_York", session: "all", session_counts: { premarket: 1 },
      session_exact: true, bar_labeling: "interval_start", total_count: bars.length, truncated: false,
      stale: false, error: "", empty_reason: "", count: bars.length, current_bar_state: "present",
      current_bar_ts: tail, expected_bucket: "2026-08-07", state_as_of: new Date(asOf * 1000).toISOString(),
      retry_at: "2030-01-01T00:00:00Z", current_bar_source: "n15-r1-synthetic",
      trading_date: "2026-08-07", expected_source_axis: "official_regular", live_leg_outcome: "bars",
      live_leg_rows: 2, current_bar_finality: "final", cache: { expires_at: 2000000000, client_ttl_sec: 300 },
      candles: period === "1m" ? bars : [bar(boundary, "20260806", "195900")],
      ...(period === "1m" ? { desk_chart: chart } : {}) }));
  });
  await page.goto(`${gateway}/trading/markets/overseas-stock`, { waitUntil: "domcontentloaded" });
  if (isMobile) {
    await page.locator('button[data-desk-symbol="AAPL"]').click();
    await expect(page.getByTestId("desk-mobile-symbol")).toBeVisible();
  }
  const chart = page.locator('[data-desk-chart-code="AAPL"]');
  await expect(chart).toHaveAttribute("data-desk-chart-count", "1");
  await page.locator('[data-desk-timeframe-option="1m"]').click();
  await expect(chart).toHaveAttribute("data-desk-chart-timeframe", "1m");
  await expect(chart).toHaveAttribute("data-desk-chart-count", "2");
  const after = page.locator('[data-desk-supply-window="synthetic-after"]');
  const daytime = page.locator('[data-desk-supply-window="synthetic-daytime"]');
  const unknown = page.locator('[data-desk-unobserved-unknown]');
  await expect(after).toContainText("애프터 공급 종료 뒤 미관측");
  await expect(daytime).toContainText("주간거래 종료 뒤 미관측");
  await expect(unknown).toContainText("일부 구간 자료 없음");
  expect(await after.textContent()).not.toBe(await unknown.textContent());
  await page.screenshot({ path: info.outputPath("n15-r1-policy-and-unknown.png"), fullPage: true });
  const unconfirmed = page.locator('[data-desk-chart-unconfirmed]');
  await expect(unconfirmed).toContainText("참고용 1봉");
  await expect(unconfirmed).toHaveAttribute("title", /19:59/);
  await expect(after).toBeVisible();
  await expect(daytime).toBeVisible();
  await page.screenshot({ path: info.outputPath("n15-r1-1959-unconfirmed-with-supply.png"), fullPage: true });
});

test("N15-R1 오래된 prefix와 새 tail 분봉을 행별로 구별한다", async ({ page }, info) => {
  await page.clock.install({ time: new Date("2026-09-04T11:00:00Z") });
  await isolate(page, Date.parse("2026-09-04T11:00:00Z"));
  const fixture = JSON.parse(readFileSync(path.resolve(__dirname, "../../../apps/open-trading-api/strategy_builder/frontend/src/lib/api/fixtures/n13-u11-today.json"), "utf8"));
  const first = fixture.expected_slots[0];
  const last = fixture.candles.length - 1;
  const staleCount = Math.min(16, Math.floor(fixture.candles.length / 2));
  fixture.candles.forEach((candle: { stale: boolean; source_acquired_at: string }, index: number) => {
    candle.stale = index < staleCount;
    candle.source_acquired_at = index < staleCount ? "2026-09-04T00:00:00+00:00" : "2026-09-04T11:00:00Z";
  });
  fixture.provider_failure_reason = "page_cap";
  fixture.provider_retry_after = null;
  fixture.provider_prefix_retry_after = "2026-09-04T11:05:00Z";
  fixture.provider_missing_range = { start_ts: first.ts, end_ts_exclusive: first.ts_end };
  await page.route("**/api/markets/realtime/minute-candles/005930?*", route => route.fulfill(json(fixture)));
  await page.goto(`${gateway}/trading/markets`, { waitUntil: "domcontentloaded" });
  if (info.project.name === "mobile-chromium") {
    await page.locator('button[data-desk-symbol="005930"]').click();
    await expect(page.getByTestId("desk-mobile-symbol")).toBeVisible();
  } else {
    await expect(page.locator('[data-desk-selected-code="005930"]')).toBeVisible();
  }
  const regular = page.getByRole(info.project.name === "mobile-chromium" ? "tab" : "button", { name: "정규장", exact: true });
  // Webpack dev can expose server-rendered controls before React attaches events.
  await expect.poll(() => regular.evaluate(button =>
    Object.keys(button).some(key => key.startsWith("__reactFiber$")),
  )).toBe(true);
  await regular.click();
  // The intraday series lives in a separate desk tab from the main candle chart.
  await page.getByRole("button", { name: info.project.name === "mobile-chromium" ? "3분봉" : "당일 3분봉", exact: true }).click();
  // a632f05c dropped the stale line markers; stale bars stay marked on the volume rows below.
  const rows = page.getByTestId("today-volume");
  await expect(rows).toHaveCount(fixture.candles.length);
  await expect(page.getByTestId("today-volume-legend")).toContainText("오래된 분봉");
  await expect(page.getByTestId("today-volume-legend")).toContainText("새 분봉");
  await expect(rows.nth(0)).toHaveAttribute("data-today-bar-stale", "true");
  await expect(rows.nth(0)).toHaveClass(/ds-today-volume--stale/);
  await expect(rows.nth(staleCount - 1)).toHaveAttribute("data-today-bar-stale", "true");
  await expect(rows.nth(staleCount)).toHaveAttribute("data-today-bar-stale", "false");
  await expect(rows.nth(staleCount)).toHaveClass(/ds-today-volume--fresh/);
  await expect(rows.nth(last)).toHaveAttribute("data-today-bar-stale", "false");
  await expect(rows.nth(last)).toHaveClass(/ds-today-volume--fresh/);
  expect(await rows.nth(0).evaluate(el => getComputedStyle(el).backgroundColor)).not.toBe(
    await rows.nth(last).evaluate(el => getComputedStyle(el).backgroundColor));
  await expect(rows.nth(0)).toHaveAttribute("title", /오래된 분봉.*취득 2026-09-04T00:00:00\+00:00/);
  await expect(rows.nth(last)).not.toHaveAttribute("title", /오래된 분봉/);
  await expect(rows.nth(0)).toBeVisible();
  await expect(rows.nth(staleCount - 1)).toBeVisible();
  await expect(rows.nth(staleCount)).toBeVisible();
  await expect(rows.nth(last)).toBeVisible();
  await rows.nth(0).scrollIntoViewIfNeeded();
  await rows.nth(last).scrollIntoViewIfNeeded();
  await page.screenshot({ path: info.outputPath("n15-r1-stale-prefix-fresh-tail.png"), fullPage: true });
});
