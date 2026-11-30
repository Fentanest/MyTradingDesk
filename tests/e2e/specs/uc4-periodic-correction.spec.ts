/** UC-4: a synthetic periodic correction reaches the focused chart in all four zones. */
import { mkdirSync } from "node:fs";
import path from "node:path";
import { expect, test } from "../support/n13-offline";

const gateway = process.env.WEB_GATEWAY_URL ?? "http://127.0.0.1:18080";
const first = Date.parse("2026-09-09T13:30:00Z") / 1000;
const date = "2026-09-09";
const hash = (v: string) => v.repeat(64);
const json = (body: unknown) => ({ status: 200, contentType: "application/json", body: JSON.stringify(body) });
const authority = (asOf: number) => ({
  schema_version: 1, market: "us", exchange: "NAS", state: "open", reason: "verified_open",
  as_of: asOf, valid_until: asOf + 30, active_session: "regular", trading_date: date,
  session_start_ts: first, calendar_state: "confirmed_open", basis: "confirmed",
  slot_generation: hash("c"), calendar_generation: hash("d"), authority_generation: hash("e"),
});
function response(period: string, limit: number, corrected: boolean, asOf: number) {
  const boundary = first + 120; // Actual observed window, exactly the two received rows.
  const bars = [first, first + 60].map((ts, index) => ({
    ts, ts_end: ts + 60, local_date: "20260909", local_time: index ? "093100" : "093000",
    local_time_end: index ? "093200" : "093100", trading_date: date, session: "regular",
    o: index ? 101 : 99, h: index ? (corrected ? 131 : 105) : 102,
    l: index ? 100 : 98, c: index ? (corrected ? 130 : 103) : 100,
    v: index ? 11 : 7, amount: 1000, origin: "ls", finality: "final",
  }));
  const sessions = (["daytime", "premarket", "regular", "after"] as const).map(session => ({
    session, trading_date: date, window_start: first, window_end: boundary,
    first_trade_ts: session === "regular" ? first : null,
    reached_start: session === "regular" ? first : null,
    reached_end: session === "regular" ? first + 120 : null,
    pagination_complete: session === "regular", session_start_reached: session === "regular",
    supply_policy_clear: true, parsing_ok: true, complete: session === "regular",
    reason: session === "regular" ? "api_observed" : "session_not_started",
    api_authority_before: boundary, request_generation: corrected ? 21 : 20,
    provider_as_of: null, provider_as_of_reason: "provider_asof_unknown",
    completed_at: boundary, observed_one_minute_count: session === "regular" ? 2 : 0,
    verified_no_trade_count: 0,
  }));
  const observation = {
    contract: "uc2_api_observation_v1", request_generation: corrected ? 21 : 20,
    api_authority_before: boundary, provider_as_of: null,
    provider_as_of_reason: "provider_asof_unknown", completed_at: boundary, sessions,
  };
  const minute = period === "1m";
  return {
    source: "uc4-synthetic", symbol: "AAPL", exchange: "NAS", exchcd: "82", period,
    timezone: "America/New_York", session: "all", session_counts: { regular: minute ? 2 : 0 },
    session_exact: true, bar_labeling: "interval_start", total_count: minute ? 2 : 0,
    truncated: false, stale: false, error: "", empty_reason: "", count: minute ? 2 : 0,
    current_bar_state: minute ? "present" : "not_expected", current_bar_ts: minute ? bars.at(-1)?.ts : null,
    expected_bucket: date, state_as_of: new Date(boundary * 1000).toISOString(),
    retry_at: new Date((boundary + 600) * 1000).toISOString(), current_bar_source: "ls",
    trading_date: date, expected_source_axis: "regular", live_leg_outcome: minute ? "bars" : "no_rows",
    live_leg_rows: minute ? 2 : 0, current_bar_finality: "final",
    cache: { expires_at: boundary + 600, client_ttl_sec: 30 }, candles: minute ? bars : [],
    chart_observation: minute ? observation : null,
    desk_chart: minute ? {
      schema_version: 1, view: "desk_all_sessions_v1", state: "available", reason: "verified_aggregate",
      request: { symbol: "AAPL", exchange: "NAS", period: "1m", days: 1, to: null, limit,
        include_today: true, session: "all", view: "desk_all_sessions_v1" },
      request_generation: hash(corrected ? "b" : "a"), content_generation: null, as_of: boundary,
      valid_until: boundary + 30, retry_at: boundary + 30, authority: authority(asOf), dispatch: "own",
      generations: { calendar: hash("d"), slot: hash("c"), source: "source-uc4", evidence: "evidence-uc4", policy: null },
      rows: [], range: null, windows: null,
      observed_rows: bars.map((bar, base_index) => ({ base_index, row_content_generation: hash("f"),
        ts: bar.ts, ts_end: bar.ts_end, market_session: "regular", attribution: "confirmed",
        reason: "raw_source_observation", native_verified: false, price_basis: "raw" })),
      confirmed_session_counts: { regular: 2 }, unconfirmed_count: 0,
      forming: null, api_observation: observation,
      ...(corrected ? { periodic_check: { contract: "uc4_periodic_check_v1", state: "applied",
        reason: "corrected", prior_request_generation: 20, prior_api_authority_before: boundary,
        request_generation: 21, api_authority_before: boundary, boundary_advanced: false, // 같은 두 봉: 경계는 앞선 응답과 같고 가격만 정정된다(요구 18).
        pages: 1, tail_reached_start: first, confirmed_from: first, confirmed_to: boundary,
        corrected: { matched: 1, price_mismatch: 1, api_only: 0, prior_only: 0 },
        newly_authoritative_rows: 0, journal_id: "pc-AAPL-21" } } : {}),
    } : null,
  };
}

test("UC-4 focused periodic correction paints the revised candle", async ({ page, isMobile }, info) => {
  await page.clock.setFixedTime(new Date((first + 420) * 1000));
  await page.route("**/api/markets/overseas/session-authority?*", async route => {
    const asOf = Math.floor(await page.evaluate(() => Date.now()) / 1000);
    return route.fulfill(json(authority(asOf)));
  });
  let checks = 0;
  await page.route("**/api/markets/overseas/candles/*", async route => {
    const url = new URL(route.request().url());
    const periodic = url.searchParams.get("validation") === "periodic";
    if (periodic) checks += 1;
    const asOf = Math.floor(await page.evaluate(() => Date.now()) / 1000);
    return route.fulfill(json(response(url.searchParams.get("period") ?? "D",
      Number(url.searchParams.get("limit") ?? 3000), periodic, asOf)));
  });
  await page.goto(`${gateway}/trading/markets/overseas-stock`, { waitUntil: "domcontentloaded" });
  if (isMobile) await page.locator("button[data-desk-symbol]").first().click();
  const chart = page.locator('[data-desk-chart-code="AAPL"]');
  await expect(chart).toBeVisible();
  await page.locator('[data-desk-timeframe-option="1m"]').click();
  await expect(chart).toHaveAttribute("data-desk-official-count", "2");
  await expect(chart.locator("[data-desk-chart-close]")).toContainText("103");
  await page.clock.runFor(181_000);
  await expect.poll(() => checks).toBeGreaterThan(0);
  await expect(chart.locator("[data-desk-chart-close]")).toContainText("130");
  const file = path.resolve(__dirname, "../../../.sol-logs/UC-4/fix1/shots", info.project.name, "periodic-corrected.png");
  mkdirSync(path.dirname(file), { recursive: true });
  await page.screenshot({ path: file, fullPage: true });
});
