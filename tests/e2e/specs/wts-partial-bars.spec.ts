/** W3: received bars stay official after a failed acquisition (KR and US), zero-volume and
 * omitted minutes show "-", and older history is never locked by a calendar reason.
 * Mock providers only; the page talks to the same-origin fixture server. */
import { test, expect } from "../support/n13-offline";
import { mkdirSync, writeFileSync } from "node:fs";
import path from "node:path";
const base = process.env.WEB_GATEWAY_URL!;
const output = process.env.N13_ARTIFACT_DIR!;
const krPath = process.env.W3_KR_PATH ?? "/markets";
const usPath = process.env.W3_US_PATH ?? "/trading/markets/overseas-stock";
test.use({ serviceWorkers: "block", video: "off", trace: "off", launchOptions: { executablePath: process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH } });
const hash = (c: string) => c.repeat(64);
const idx = [0, 1, 2, 3, 4, 5, 7]; // minute 5 is a provider zero-volume row, minute 6 is omitted
const failedAcquisition = (end: number) => ({ contract: "minute_first_page_v1", state: "failed", acquisition_id: "w3", revision: 2,
  continuation: null, request_generation: 1, api_authority_before: end, deadline_ms: 20000, provider_calls_total: 2,
  complete: false, pagination_complete: false, display_rows: [] });
const volume = (i: number) => (i === 5 ? 0 : i + 1);

async function readTooltips(page: import("@playwright/test").Page, name: string) {
  const b = (await page.locator("[data-desk-chart-canvas]").boundingBox())!;
  const tip = page.locator("[data-desk-chart-crosshair]");
  const seen = new Set<string>();
  for (let ratio = 0.97; ratio > 0.03; ratio -= 0.02) {
    await page.mouse.move(b.x + b.width * ratio, b.y + 100);
    const text = (await tip.textContent()) ?? "";
    if (text) seen.add(text);
  }
  mkdirSync(output, { recursive: true });
  writeFileSync(path.join(output, `${name}-tooltips.json`), JSON.stringify([...seen], null, 2));
  await page.screenshot({ path: path.join(output, `${name}.png`) });
  return [...seen].join("\n");
}

test("KR gap notice without acquisition keeps received bars, MA5 and '-' for zero-volume and omitted minutes", async ({ page }) => {
  test.setTimeout(120_000);
  const start = Date.parse("2026-11-04T00:00:00Z") / 1000, end = start + 600;
  await page.route("**/auth/status", r => r.fulfill({ json: { configured: true, authenticated: true } }));
  await page.route("**/api/markets/watchlists/domestic", r => r.fulfill({ json: { data: { configured: true, entries: [{ code: "005930", name: "삼성전자", exchange: "kospi" }] } } }));
  await page.route("**/api/markets/realtime/minute-candles/cancel", r => r.fulfill({ json: { state: "cancelled", gate_closed: true, core_ack: true } }));
  await page.route("**/api/markets/realtime/minute-candles/*", r => {
    if (new URL(r.request().url()).searchParams.get("window") === "today") return r.fallback();
    const row = (i: number) => ({ ts: start + i * 60, open: 70000 + i * 100, high: 70000 + i * 100, low: 70000 + i * 100, close: 70000 + i * 100, volume: volume(i) });
    return r.fulfill({ json: { source: "history-cache:KIS", venue: "unified", period: "1m", error: "", current_bar_state: "not_expected", verified: false,
      candles: idx.map(i => { const c = row(i); return { ts: c.ts, o: c.open, h: c.high, l: c.low, c: c.close, v: c.volume, finality: "final" }; }),
      provider_error_class: "gap", provider_failure_reason: "일부 구간을 받지 못했습니다", empty_reason: "",
      minute_display: { api_authority_before: end, minutes: idx.map(i => ({ candle: row(i), session: "UN:regular", trading_date: "2026-11-04", finality: "final" })),
        sessions: [{ session: "UN:regular", trading_date: "2026-11-04", window_start: start, window_end: end, first_trade_ts: start, api_authority_before: end,
          complete: false, pagination_complete: false, session_start_reached: false, supply_policy_clear: true, parsing_ok: true }] } } });
  });
  await page.goto(base + krPath);
  await page.locator('[data-desk-symbol="005930"]').click();
  await page.locator('[data-desk-timeframe-option="1m"]').click();
  const chart = page.locator('[data-desk-chart-code="005930"][data-desk-chart-timeframe="1m"]');
  await expect.poll(async () => Number(await chart.getAttribute("data-desk-chart-count"))).toBe(8);
  await expect(chart.locator("[data-desk-provider-failure]")).toHaveText("일부 구간을 받지 못했습니다");
  await expect(chart.locator("[data-desk-provider-failure]")).toBeVisible();
  await expect(page.getByText("일부 구간 자료 없음")).toHaveCount(0);
  const all = await readTooltips(page, "kr-partial");
  expect(all).toMatch(/09:04시 70,400원[\s\S]*MA5 70,200원/);
  expect(all).toMatch(/09:05시 -고 -저 -종 -무거래량 0주/);
  expect(all).toMatch(/09:06시 -고 -저 -종 -무거래 · 표시용 분봉/);
});

test("US failed acquisition keeps received bars and MA5; zero-volume and omitted minutes show '-'", async ({ page }) => {
  test.setTimeout(120_000);
  const first = Date.parse("2026-09-09T13:30:00Z") / 1000, end = first + 600, date = "2026-09-09";
  const sessionDoc = (session: string) => { const regular = session === "regular";
    return { session, trading_date: date, window_start: first, window_end: end, first_trade_ts: regular ? first : null,
      reached_start: regular ? first : null, reached_end: regular ? first + 7 * 60 : null, pagination_complete: false,
      session_start_reached: false, supply_policy_clear: true, parsing_ok: true, complete: false,
      reason: regular ? "api_observed" : "session_not_started", api_authority_before: end, request_generation: end,
      provider_as_of: null, provider_as_of_reason: "provider_asof_unknown", completed_at: end,
      observed_one_minute_count: regular ? idx.length : 0, verified_no_trade_count: 0 }; };
  const bars = idx.map(i => ({ ts: first + i * 60, ts_end: first + i * 60 + 60, local_date: "20260909", local_time: "093000", local_time_end: "093100",
    trading_date: date, session: "regular", o: 100 + i, h: 100 + i, l: 100 + i, c: 100 + i, v: volume(i), amount: 1000, origin: "ls", finality: "final" }));
  const authority = { schema_version: 1, market: "us", exchange: "NAS", state: "open", reason: "verified_open", as_of: end, valid_until: end + 30,
    active_session: "regular", trading_date: date, session_start_ts: first, calendar_state: "confirmed_open", basis: "confirmed",
    slot_generation: hash("c"), calendar_generation: hash("d"), authority_generation: hash("e") };
  const observation = { contract: "uc2_api_observation_v1", request_generation: end, api_authority_before: end, provider_as_of: null,
    provider_as_of_reason: "provider_asof_unknown", completed_at: end,
    sessions: (["daytime", "premarket", "regular", "after"] as const).map(sessionDoc) };
  const response = (limit: number) => ({ source: "w3-synthetic", symbol: "AAPL", exchange: "NAS", exchcd: "82", period: "1m", timezone: "America/New_York",
    session: "all", session_counts: { regular: idx.length }, session_exact: true, bar_labeling: "interval_start", total_count: idx.length, truncated: false,
    stale: false, error: "", empty_reason: "", count: idx.length, current_bar_state: "not_expected", current_bar_ts: null, expected_bucket: date,
    state_as_of: new Date(end * 1000).toISOString(), retry_at: new Date((end + 600) * 1000).toISOString(), current_bar_source: "ls", trading_date: date,
    expected_source_axis: "regular", live_leg_outcome: "bars", live_leg_rows: idx.length, current_bar_finality: "final",
    cache: { expires_at: end + 600, client_ttl_sec: 30 }, candles: bars, chart_observation: observation, verified: false,
    chart_acquisition: failedAcquisition(end),
    desk_chart: { schema_version: 1, view: "desk_all_sessions_v1", state: "available", reason: "raw_source_observation",
      request: { symbol: "AAPL", exchange: "NAS", period: "1m", days: 1, to: null, limit, include_today: true, session: "all", view: "desk_all_sessions_v1" },
      request_generation: hash("a"), content_generation: null, as_of: end, valid_until: end + 30, retry_at: end + 30, authority, dispatch: "own",
      generations: { calendar: hash("d"), slot: hash("c"), source: "source-w3", evidence: "evidence-w3", policy: null }, rows: [], range: null, windows: null,
      observed_rows: bars.map((bar, base_index) => ({ base_index, row_content_generation: hash("f"), ts: bar.ts, ts_end: bar.ts_end, market_session: "regular",
        attribution: "confirmed", reason: "raw_source_observation", native_verified: false, price_basis: "raw" })),
      confirmed_session_counts: { regular: idx.length }, unconfirmed_count: 0, forming: null, api_observation: observation } });
  await page.route("**/auth/status", r => r.fulfill({ json: { configured: true, authenticated: true } }));
  await page.route("**/api/markets/realtime/minute-candles/cancel", r => r.fulfill({ json: { state: "cancelled", gate_closed: true, core_ack: true } }));
  await page.route("**/api/markets/overseas/session-authority?*", r => r.fulfill({ json: authority }));
  await page.route("**/api/markets/overseas/candles/*", r => {
    const u = new URL(r.request().url()), period = u.searchParams.get("period")!;
    const f = response(Number(u.searchParams.get("limit") ?? 3000));
    return r.fulfill({ json: period.endsWith("m") ? { ...f, period } : { ...f, period, candles: [], count: 0, desk_chart: null, chart_observation: null, chart_acquisition: undefined } });
  });
  await page.goto(base + usPath);
  await page.locator('[data-desk-timeframe-option="1m"]').click();
  const chart = page.locator('[data-desk-chart-code="AAPL"][data-desk-chart-timeframe="1m"]');
  await expect.poll(async () => Number(await chart.getAttribute("data-desk-chart-count"))).toBe(8);
  await expect(page.getByText("통신 오류 · 부분 자료 기준")).toBeVisible();
  await expect(page.getByText("일부 구간 자료 없음")).toHaveCount(0);
  const all = await readTooltips(page, "us-partial");
  expect(all).toMatch(/MA5 102원|MA5 \$?102/);
  expect(all).toMatch(/09:35시 -고 -저 -종 -무거래/);
  expect(all).toMatch(/09:36시 -고 -저 -종 -무거래 · 표시용 분봉/);
});

test("older history keeps loading when the server still reports calendar_unverified", async ({ page }) => {
  test.setTimeout(120_000);
  const start = Date.parse("2026-11-04T00:00:00Z") / 1000;
  let olderCalls = 0;
  await page.route("**/auth/status", r => r.fulfill({ json: { configured: true, authenticated: true } }));
  await page.route("**/api/markets/watchlists/domestic", r => r.fulfill({ json: { data: { configured: true, entries: [{ code: "005930", name: "삼성전자", exchange: "kospi" }] } } }));
  await page.route("**/api/markets/realtime/minute-candles/cancel", r => r.fulfill({ json: { state: "cancelled", gate_closed: true, core_ack: true } }));
  await page.route("**/api/markets/realtime/daily-candles/*", r => {
    const u = new URL(r.request().url());
    const older = u.searchParams.has("to") && Number(u.searchParams.get("limit")) >= 2000;
    if (older) olderCalls++;
    const day = (i: number) => ({ ts: Date.parse("2026-10-01T00:00:00Z") / 1000 + (older ? i - 40 : i) * 86400, o: 100, h: 101, l: 99, c: 100 + i, v: 5 + i, finality: "final" });
    return r.fulfill({ json: { venue: "unified", period: "D", candles: Array.from({ length: 40 }, (_, i) => day(i)), current_bar_state: "not_expected", live_leg_outcome: "no_row",
      ...(older ? { cache_reason: "calendar_unverified" } : {}) } });
  });
  void start;
  await page.goto(base + krPath);
  await page.locator('[data-desk-symbol="005930"]').click();
  await page.locator('[data-desk-timeframe-option="D"]').click();
  const chart = page.locator('[data-desk-chart-code="005930"][data-desk-chart-timeframe="D"]');
  await expect.poll(async () => Number(await chart.getAttribute("data-desk-chart-count"))).toBeGreaterThan(0);
  const canvas = page.locator("[data-desk-chart-canvas]"), b = (await canvas.boundingBox())!;
  await page.mouse.move(b.x + b.width * 0.2, b.y + 120);
  await page.mouse.down();
  await page.mouse.move(b.x + b.width * 0.95, b.y + 120, { steps: 12 });
  await page.mouse.up();
  await expect.poll(() => olderCalls).toBeGreaterThan(0);
  await expect(page.getByText("장 달력 확인 전")).toHaveCount(0);
  await expect.poll(async () => Number(await chart.getAttribute("data-desk-chart-count"))).toBeGreaterThan(40);
  await page.screenshot({ path: path.join(output, "older-history.png") });
});

test("a late response for a previous symbol never replaces the selected symbol's chart", async ({ page }) => {
  test.setTimeout(120_000);
  const start = Date.parse("2026-11-04T00:00:00Z") / 1000, end = start + 600;
  let release!: () => void;
  const gate = new Promise<void>(r => { release = r; });
  const served: string[] = [];
  await page.route("**/auth/status", r => r.fulfill({ json: { configured: true, authenticated: true } }));
  await page.route("**/api/markets/watchlists/domestic", r => r.fulfill({ json: { data: { configured: true, entries: [
    { code: "005930", name: "삼성전자", exchange: "kospi" }, { code: "000660", name: "SK하이닉스", exchange: "kospi" }] } } }));
  await page.route("**/api/markets/realtime/minute-candles/cancel", r => r.fulfill({ json: { state: "cancelled", gate_closed: true, core_ack: true } }));
  await page.route("**/api/markets/realtime/minute-candles/*", async r => {
    const u = new URL(r.request().url());
    if (u.searchParams.get("window") === "today") return r.fallback();
    const code = u.pathname.split("/").at(-1)!;
    if (code === "005930") await gate; // the first symbol answers only after the user switched away
    served.push(code);
    const base = code === "005930" ? 70000 : 200000;
    const rows = [0, 1, 2].map(i => ({ ts: start + i * 60, o: base + i, h: base + i, l: base + i, c: base + i, v: i + 1, finality: "final" }));
    return r.fulfill({ json: { source: "history-cache:KIS", venue: "unified", period: "1m", error: "", current_bar_state: "not_expected", candles: rows,
      minute_display: { api_authority_before: end, minutes: rows.map(c => ({ candle: { ts: c.ts, open: c.o, high: c.h, low: c.l, close: c.c, volume: c.v }, session: "UN:regular", trading_date: "2026-11-04", finality: "final" })),
        sessions: [{ session: "UN:regular", trading_date: "2026-11-04", window_start: start, window_end: end, first_trade_ts: start, api_authority_before: end,
          complete: true, pagination_complete: true, session_start_reached: true, supply_policy_clear: true, parsing_ok: true }] } } });
  });
  await page.goto(base + krPath);
  await page.locator('[data-desk-symbol="005930"]').click();
  await page.locator('[data-desk-timeframe-option="1m"]').click();
  await page.locator('[data-desk-symbol="000660"]').click();
  const second = page.locator('[data-desk-chart-code="000660"][data-desk-chart-timeframe="1m"]');
  await expect.poll(async () => Number(await second.getAttribute("data-desk-chart-count"))).toBeGreaterThan(0);
  release();
  await expect.poll(() => served.includes("005930")).toBe(true);
  await page.waitForTimeout(800);
  await expect(page.locator('[data-desk-chart-code="000660"][data-desk-chart-timeframe="1m"]')).toBeAttached();
  await expect(page.locator('[data-desk-chart-code="005930"]')).toHaveCount(0);
  const all = await readTooltips(page, "late-response");
  expect(all).toMatch(/200,00\d원/);
  expect(all).not.toMatch(/70,00\d원/);
});
