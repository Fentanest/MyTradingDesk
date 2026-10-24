/** UC-5: synthetic responses only; runs in desktop/mobile × four browser zones. */
import { expect, test } from "../support/n13-offline";

const gateway = process.env.WEB_GATEWAY_URL ?? "http://127.0.0.1:18080";
const hash = (letter: string) => letter.repeat(64);
const first = Date.parse("2026-09-09T13:30:00Z") / 1000;
const end = first + 6 * 60;
const date = "2026-09-09";
const json = (body: unknown) => ({ status: 200, contentType: "application/json", body: JSON.stringify(body) });

function completion(session: "daytime" | "premarket" | "regular" | "after") {
  const complete = session === "regular";
  return { session, trading_date: date, window_start: first, window_end: end,
    first_trade_ts: complete ? first : null, reached_start: complete ? first : null,
    reached_end: complete ? first + 4 * 60 : null,
    pagination_complete: complete, session_start_reached: complete,
    supply_policy_clear: true, parsing_ok: true, complete,
    reason: complete ? "api_observed" : "session_not_started", api_authority_before: end,
    request_generation: end, provider_as_of: null, provider_as_of_reason: "provider_asof_unknown",
    completed_at: end, observed_one_minute_count: complete ? 2 : 0, verified_no_trade_count: 0 };
}

function chartResponse(limit: number) {
  const bars = [first, first + 3 * 60].map((ts, index) => ({
    ts, ts_end: ts + 60, local_date: "20260909", local_time: index ? "093300" : "093000",
    local_time_end: index ? "093400" : "093100", trading_date: date, session: "regular",
    o: index ? 102 : 99, h: index ? 105 : 102, l: index ? 101 : 98,
    c: index ? 103 : 100, v: index ? 11 : 7, amount: 1000, origin: "ls", finality: "final",
  }));
  const authority = { schema_version: 1, market: "us", exchange: "NAS", state: "open",
    reason: "verified_open", as_of: end, valid_until: end + 30, active_session: "regular",
    trading_date: date, session_start_ts: first, calendar_state: "confirmed_open", basis: "confirmed",
    slot_generation: hash("c"), calendar_generation: hash("d"), authority_generation: hash("e") };
  const observation = { contract: "uc2_api_observation_v1", request_generation: end,
    api_authority_before: end, provider_as_of: null, provider_as_of_reason: "provider_asof_unknown",
    completed_at: end, sessions: (["daytime", "premarket", "regular", "after"] as const).map(completion) };
  return {
    source: "uc5-synthetic", symbol: "AAPL", exchange: "NAS", exchcd: "82", period: "1m",
    timezone: "America/New_York", session: "all", session_counts: { regular: 2 },
    session_exact: true, bar_labeling: "interval_start", total_count: 2,
    truncated: false, stale: false, error: "", empty_reason: "", count: 2,
    current_bar_state: "present", current_bar_ts: bars.at(-1)?.ts,
    expected_bucket: date, state_as_of: new Date(end * 1000).toISOString(),
    retry_at: new Date((end + 600) * 1000).toISOString(), current_bar_source: "ls",
    trading_date: date, expected_source_axis: "regular", live_leg_outcome: "bars",
    live_leg_rows: 2, current_bar_finality: "final", cache: { expires_at: end + 600, client_ttl_sec: 30 },
    candles: bars, chart_observation: observation,
    desk_chart: {
      schema_version: 1, view: "desk_all_sessions_v1", state: "available", reason: "verified_aggregate",
      request: { symbol: "AAPL", exchange: "NAS", period: "1m", days: 1, to: null, limit,
        include_today: true, session: "all", view: "desk_all_sessions_v1" },
      request_generation: hash("a"), content_generation: null, as_of: end,
      valid_until: end + 30, retry_at: end + 30, authority, dispatch: "own",
      generations: { calendar: hash("d"), slot: hash("c"), source: "source-uc5", evidence: "evidence-uc5", policy: null },
      rows: [], range: null, windows: null,
      observed_rows: bars.map((bar, base_index) => ({ base_index, row_content_generation: hash("f"),
        ts: bar.ts, ts_end: bar.ts_end, market_session: "regular", attribution: "confirmed",
        reason: "raw_source_observation", native_verified: false, price_basis: "raw" })),
      supply_windows: [], confirmed_session_counts: { regular: 2 }, unconfirmed_count: 0,
      forming: null, api_observation: observation,
    },
  };
}

function socketEstimateResponse(limit: number) {
  const fixture = chartResponse(limit);
  const firstTrade = first + 4 * 60; // 09:34 ET
  const actual = { ...fixture.candles[0], ts: firstTrade, ts_end: firstTrade + 60,
    local_time: "093400", local_time_end: "093500", c: 100, v: 7 };
  const session = { ...completion("regular"), first_trade_ts: firstTrade,
    reached_start: firstTrade, reached_end: firstTrade + 60, observed_one_minute_count: 1 };
  const observation = { ...fixture.chart_observation,
    sessions: (["daytime", "premarket", "regular", "after"] as const)
      .map(axis => axis === "regular" ? session : completion(axis)) };
  return { ...fixture, candles: [actual], count: 1, total_count: 1,
    current_bar_ts: firstTrade, session_counts: { regular: 1 }, live_leg_rows: 1,
    chart_observation: observation,
    desk_chart: { ...fixture.desk_chart, api_observation: observation,
      confirmed_session_counts: { regular: 1 },
      observed_rows: [{ ...fixture.desk_chart.observed_rows[0], ts: firstTrade, ts_end: firstTrade + 60 }],
      windows: [{ trading_date: date, session: "regular", session_start_ts: first,
        end_ts: end + 3600, calendar_generation: hash("d"), slot_generation: hash("c") }] } };
}

function socketBoundaryReceiptResponse(limit: number) {
  const fixture = chartResponse(limit);
  const closed = { ...fixture.candles[0], ts: end - 60, ts_end: end,
    local_time: "093500", local_time_end: "093600", o: 98, h: 101, l: 97, c: 100, v: 7 };
  const session = { ...completion("regular"), first_trade_ts: closed.ts,
    reached_start: closed.ts, reached_end: end, observed_one_minute_count: 1 };
  const observation = { ...fixture.chart_observation,
    sessions: (["daytime", "premarket", "regular", "after"] as const)
      .map(axis => axis === "regular" ? session : completion(axis)) };
  return { ...fixture, candles: [closed], count: 1, total_count: 1,
    current_bar_ts: closed.ts, session_counts: { regular: 1 }, live_leg_rows: 1,
    chart_observation: observation,
    desk_chart: { ...fixture.desk_chart, api_observation: observation,
      confirmed_session_counts: { regular: 1 },
      observed_rows: [{ ...fixture.desk_chart.observed_rows[0], ts: closed.ts, ts_end: end }],
      windows: [{ trading_date: date, session: "regular", session_start_ts: first,
        end_ts: end + 3600, calendar_generation: hash("d"), slot_generation: hash("c") }],
      rows: [{ ts: end, ts_end: end + 60, trading_date: date, market_session: "regular",
        attribution: "confirmed", kind: "own_minute", state: "forming", reason: "verified_prefix",
        price_basis: "raw", o: 100, h: 105, l: 100, c: 105, v: 9,
        data_as_of: end + 10, required_count: 1, verified_trade_count: 1,
        verified_no_trade_count: 0, source_generation: "source-uc5",
        evidence_generation: "evidence-uc5", origin: "observed" }] } };
}

async function mockQuoteStream(page: import("@playwright/test").Page) {
  await page.addInitScript(() => {
    const Native = window.EventSource;
    const sources: Array<EventTarget & { readyState: number; emit: (frame: unknown) => void }> = [];
    class QuoteSource extends EventTarget {
      static CONNECTING = 0; static OPEN = 1; static CLOSED = 2;
      readonly CONNECTING = 0; readonly OPEN = 1; readonly CLOSED = 2;
      readyState = 1;
      onopen: ((event: Event) => void) | null = null;
      onerror: ((event: Event) => void) | null = null;
      onmessage: ((event: MessageEvent) => void) | null = null;
      constructor(url: string | URL, init?: EventSourceInit) {
        super();
        if (!String(url).includes("/api/markets/realtime/stream")) {
          return new Native(url, init) as unknown as QuoteSource;
        }
        sources.push(this);
      }
      close() { this.readyState = 2; }
      emit(frame: unknown) { this.onmessage?.(new MessageEvent("message", { data: JSON.stringify(frame) })); }
    }
    Object.defineProperty(window, "EventSource", { value: QuoteSource });
    (window as Window & { __uc5QuoteMock?: { count: () => number; emit: (frame: unknown) => void } }).__uc5QuoteMock = {
      count: () => sources.filter(source => source.readyState === 1).length,
      emit: frame => sources.filter(source => source.readyState === 1).forEach(source => source.emit(frame)),
    };
  });
}

test("UC-5 inferred 1m and mixed 5m display, N bars and zone independent timestamps", async ({ page, isMobile }) => {
  await page.clock.setFixedTime(new Date(end * 1000));
  await page.route("**/api/markets/overseas/session-authority?*", route =>
    route.fulfill(json(chartResponse(3000).desk_chart.authority)));
  await page.route("**/api/markets/overseas/candles/*", route => {
    const url = new URL(route.request().url());
    const fixture = chartResponse(Number(url.searchParams.get("limit") ?? 3000));
    if (url.searchParams.get("period") !== "1m") {
      return route.fulfill(json({ ...fixture, period: "D", candles: [], count: 0,
        total_count: 0, current_bar_state: "not_expected", current_bar_ts: null,
        desk_chart: null, chart_observation: null }));
    }
    return route.fulfill(json(fixture));
  });
  await page.goto(`${gateway}/trading/markets/overseas-stock`, { waitUntil: "domcontentloaded" });
  if (isMobile) await page.locator("button[data-desk-symbol]").first().click();
  const chart = page.locator('[data-desk-chart-code="AAPL"]');
  await expect(chart).toBeVisible();
  await page.locator('[data-desk-timeframe-option="1m"]').click();
  await expect(chart).toHaveAttribute("data-desk-chart-count", "6");
  await expect(chart).toHaveAttribute("data-desk-official-count", "2");
  await expect(chart).toHaveAttribute("data-desk-estimated-count", "4");
  await page.getByLabel("최근 N봉만 표시").fill("5");
  await page.getByLabel("최근 N봉만 표시").press("Enter");
  await expect(page.getByLabel("최근 N봉만 표시")).toHaveValue("5");
  const canvas = page.locator("[data-desk-chart-canvas]");
  await expect.poll(async () => {
    const raw = await canvas.getAttribute("data-desk-visible-logical-range");
    if (!raw) return null;
    const range = JSON.parse(raw) as { from: number; to: number };
    return Math.min(5, Math.round(range.to)) - Math.max(0, Math.round(range.from)) + 1;
  }).toBe(5);
  if (isMobile) await page.locator("[data-desk-chart-viewport]").scrollIntoViewIfNeeded();
  const bounds = await canvas.boundingBox();
  expect(bounds).not.toBeNull();
  const readout = page.locator("[data-desk-chart-crosshair]");
  const viewport = page.viewportSize();
  const y = isMobile
    ? Math.max(100, Math.min(viewport!.height - 100, bounds!.y + bounds!.height * 0.3))
    : bounds!.y + Math.min(80, bounds!.height / 4);
  let foundEstimate = false;
  const cdp = isMobile ? await page.context().newCDPSession(page) : null;
  for (const fraction of [0.1, 0.15, 0.25, 0.35, 0.45, 0.55, 0.65, 0.75]) {
    const rawX = bounds!.x + bounds!.width * fraction;
    const x = isMobile ? Math.max(30, Math.min(viewport!.width - 30, rawX)) : rawX;
    if (cdp) {
      await cdp.send("Input.dispatchTouchEvent", { type: "touchStart", touchPoints: [{ x, y, id: 1 }] });
      await page.waitForTimeout(300);
      await cdp.send("Input.dispatchTouchEvent", { type: "touchMove", touchPoints: [{ x: x + 1, y, id: 1 }] });
    } else {
      await page.mouse.move(x, y);
    }
    const value = await readout.textContent();
    if (cdp) await cdp.send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] });
    if (value?.includes("표시용 분봉 · 지표에서 제외")) { foundEstimate = true; break; }
  }
  expect(foundEstimate, "an inferred 1m candle must explain its estimate in the real crosshair").toBe(true);
  const beforeZoom = JSON.parse((await canvas.getAttribute("data-desk-visible-logical-range"))!) as { from: number; to: number };
  const centerX = Math.max(100, Math.min(viewport!.width - 100, bounds!.x + bounds!.width * 0.5));
  const centerY = Math.max(100, Math.min(viewport!.height - 100, bounds!.y + bounds!.height * 0.45));
  if (cdp) {
    const fingers = (distance: number) => [
      { x: centerX - distance, y: centerY, id: 1 },
      { x: centerX + distance, y: centerY, id: 2 },
    ];
    await cdp.send("Input.dispatchTouchEvent", { type: "touchStart", touchPoints: fingers(25) });
    for (const distance of [35, 50, 70, 90]) {
      await cdp.send("Input.dispatchTouchEvent", { type: "touchMove", touchPoints: fingers(distance) });
      await page.waitForTimeout(25);
    }
    await cdp.send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] });
    await cdp.detach();
  } else {
    await page.mouse.move(centerX, centerY);
    await page.mouse.wheel(0, -500);
  }
  await expect.poll(async () => {
    const raw = await canvas.getAttribute("data-desk-visible-logical-range");
    if (!raw) return null;
    const range = JSON.parse(raw) as { from: number; to: number };
    return range.to - range.from;
  }).toBeLessThan(beforeZoom.to - beforeZoom.from - 0.3);
  await page.locator('[data-desk-timeframe-option="5m"]').click();
  await expect(chart).toHaveAttribute("data-desk-chart-count", "2");
  await expect(chart).toHaveAttribute("data-desk-official-count", "1");
  await expect(chart).toHaveAttribute("data-desk-mixed-count", "1");
  await expect(chart).toHaveAttribute("data-desk-estimated-count", "1");
});

test("UC-5 socket trade changes an estimate-only 5m candle and its real crosshair to mixed", async ({ page, isMobile }) => {
  await page.clock.setFixedTime(new Date(end * 1000));
  await mockQuoteStream(page);
  await page.route("**/api/markets/overseas/session-authority?*", route =>
    route.fulfill(json(socketEstimateResponse(3000).desk_chart.authority)));
  await page.route("**/api/markets/overseas/candles/*", route => {
    const url = new URL(route.request().url());
    const fixture = socketEstimateResponse(Number(url.searchParams.get("limit") ?? 3000));
    if (url.searchParams.get("period") !== "1m") {
      return route.fulfill(json({ ...fixture, period: "D", candles: [], count: 0,
        total_count: 0, current_bar_state: "not_expected", current_bar_ts: null,
        desk_chart: null, chart_observation: null }));
    }
    return route.fulfill(json(fixture));
  });
  await page.goto(`${gateway}/trading/markets/overseas-stock`, { waitUntil: "domcontentloaded" });
  if (isMobile) await page.locator("button[data-desk-symbol]").first().click();
  const chart = page.locator('[data-desk-chart-code="AAPL"]');
  await expect(chart).toBeVisible();
  await page.locator('[data-desk-timeframe-option="5m"]').click();
  await expect(chart).toHaveAttribute("data-desk-chart-count", "2");
  await expect(chart).toHaveAttribute("data-desk-estimated-count", "1");
  await expect.poll(() => page.evaluate(() =>
    (window as Window & { __uc5QuoteMock?: { count: () => number } }).__uc5QuoteMock?.count() ?? 0,
  )).toBeGreaterThan(0);
  if (isMobile) await page.locator("[data-desk-chart-viewport]").scrollIntoViewIfNeeded();
  const canvas = page.locator("[data-desk-chart-canvas]");
  const readout = page.locator("[data-desk-chart-crosshair]");
  const bounds = await canvas.boundingBox();
  expect(bounds).not.toBeNull();
  const viewport = page.viewportSize()!;
  const y = isMobile
    ? Math.max(100, Math.min(viewport.height - 100, bounds!.y + bounds!.height * 0.3))
    : bounds!.y + Math.min(80, bounds!.height / 4);
  const cdp = isMobile ? await page.context().newCDPSession(page) : null;
  let estimateX: number | null = null;
  const hover = async (x: number) => {
    if (cdp) {
      await cdp.send("Input.dispatchTouchEvent", { type: "touchStart", touchPoints: [{ x, y, id: 1 }] });
      await page.waitForTimeout(300);
      await cdp.send("Input.dispatchTouchEvent", { type: "touchMove", touchPoints: [{ x: x + 1, y, id: 1 }] });
    } else await page.mouse.move(x, y);
    const value = await readout.textContent();
    if (cdp) await cdp.send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] });
    return value;
  };
  for (const fraction of [0.1, 0.2, 0.3, 0.4, 0.5, 0.6, 0.7, 0.8, 0.9]) {
    const rawX = bounds!.x + bounds!.width * fraction;
    const x = isMobile ? Math.max(30, Math.min(viewport.width - 30, rawX)) : rawX;
    if ((await hover(x))?.includes("표시용 분봉 · 지표에서 제외")) { estimateX = x; break; }
  }
  expect(estimateX, "the estimate-only bucket must appear in the real crosshair").not.toBeNull();
  await page.evaluate(() => {
    const frame = { code: "AAPL", market: "us-nasdaq", feed_mode: "unified",
      price: 105, change: 1, change_pct: 1, trade_volume: 2, acc_volume: 2,
      open: 105, high: 105, low: 105, price_basis: "raw", date: "20260909",
      trade_time: "093610", kor_date: "20260909", kor_time: "223610",
      tz: "America/New_York", session_code: "regular", session: "정규장",
      recv_ts: Date.parse("2026-09-09T13:36:10Z"), present: true };
    (window as Window & { __uc5QuoteMock?: { emit: (frame: unknown) => void } }).__uc5QuoteMock?.emit(frame);
  });
  await expect.poll(async () => hover(estimateX!)).toContain("표시용 분봉 포함 1분 · 실거래 기준");
  expect(await readout.textContent()).not.toContain("표시용 분봉 · 지표에서 제외");
  if (cdp) await cdp.detach();
});

test("UC-5 boundary receipt does not double socket volume in a 5m crosshair", async ({ page, isMobile }) => {
  await page.clock.setFixedTime(new Date(end * 1000));
  await mockQuoteStream(page);
  await page.route("**/api/markets/overseas/session-authority?*", route =>
    route.fulfill(json(socketBoundaryReceiptResponse(3000).desk_chart.authority)));
  await page.route("**/api/markets/overseas/candles/*", route => {
    const url = new URL(route.request().url());
    const fixture = socketBoundaryReceiptResponse(Number(url.searchParams.get("limit") ?? 3000));
    if (url.searchParams.get("period") !== "1m") {
      return route.fulfill(json({ ...fixture, period: "D", candles: [], count: 0,
        total_count: 0, current_bar_state: "not_expected", current_bar_ts: null,
        desk_chart: null, chart_observation: null }));
    }
    return route.fulfill(json(fixture));
  });
  await page.goto(`${gateway}/trading/markets/overseas-stock`, { waitUntil: "domcontentloaded" });
  if (isMobile) await page.locator("button[data-desk-symbol]").first().click();
  const chart = page.locator('[data-desk-chart-code="AAPL"]');
  await expect(chart).toBeVisible();
  await page.locator('[data-desk-timeframe-option="5m"]').click();
  await expect(chart).toHaveAttribute("data-desk-official-count", "1");
  await expect.poll(() => page.evaluate(() =>
    (window as Window & { __uc5QuoteMock?: { count: () => number } }).__uc5QuoteMock?.count() ?? 0,
  )).toBeGreaterThan(0);
  await page.evaluate(() => {
    const frame = { code: "AAPL", market: "us-nasdaq", feed_mode: "unified",
      price: 105, change: 1, change_pct: 1, trade_volume: 2, acc_volume: 2,
      open: 105, high: 105, low: 105, price_basis: "raw", date: "20260909",
      trade_time: "093610", kor_date: "20260909", kor_time: "223610",
      tz: "America/New_York", session_code: "regular", session: "정규장",
      recv_ts: Date.parse("2026-09-09T13:36:10Z"), present: true };
    (window as Window & { __uc5QuoteMock?: { emit: (frame: unknown) => void } }).__uc5QuoteMock?.emit(frame);
  });
  await expect(chart.locator("[data-desk-chart-close]")).toHaveAttribute("data-desk-chart-live", "true");
  if (isMobile) await page.locator("[data-desk-chart-viewport]").scrollIntoViewIfNeeded();
  const canvas = page.locator("[data-desk-chart-canvas]");
  const readout = page.locator("[data-desk-chart-crosshair]");
  const bounds = await canvas.boundingBox();
  expect(bounds).not.toBeNull();
  const viewport = page.viewportSize()!;
  const y = isMobile
    ? Math.max(100, Math.min(viewport.height - 100, bounds!.y + bounds!.height * 0.3))
    : bounds!.y + Math.min(80, bounds!.height / 4);
  const cdp = isMobile ? await page.context().newCDPSession(page) : null;
  let volumeReadout = "";
  for (const fraction of [0.3, 0.5, 0.7, 0.8, 0.9, 0.95]) {
    const rawX = bounds!.x + bounds!.width * fraction;
    const x = isMobile ? Math.max(30, Math.min(viewport.width - 30, rawX)) : rawX;
    if (cdp) {
      await cdp.send("Input.dispatchTouchEvent", { type: "touchStart", touchPoints: [{ x, y, id: 1 }] });
      await page.waitForTimeout(300);
      await cdp.send("Input.dispatchTouchEvent", { type: "touchMove", touchPoints: [{ x: x + 1, y, id: 1 }] });
    } else await page.mouse.move(x, y);
    volumeReadout = await readout.textContent() ?? "";
    if (cdp) await cdp.send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] });
    if (volumeReadout.includes("량 9")) break;
  }
  if (cdp) await cdp.detach();
  expect(volumeReadout).toContain("량 9"); // closed API 7 + socket 2; receipt 9 is excluded
});
