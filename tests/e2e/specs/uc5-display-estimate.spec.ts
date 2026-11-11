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
      confirmed_session_counts: { regular: 2 }, unconfirmed_count: 0,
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
  // Touch the candle first: ending a touch in the empty left area requests
  // older history and can replay the HTTP fixture before the next sample.
  for (const fraction of [0.6, 0.7, 0.8, 0.5, 0.3, 0.9, 0.95]) {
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


for (const market of ["kr", "us"] as const) {
  test(`UC-5 ${market} recent N slots stay fixed through 30s and a background correction`, async ({ page, isMobile }, info) => {
    test.setTimeout(90_000);
    await page.clock.setFixedTime(new Date(end * 1000));
    let corrected = false;
    let refreshes = 0;
    await page.route("**/api/markets/overseas/session-authority?*", route =>
      route.fulfill(json(chartResponse(3000).desk_chart.authority)));
    const candles = async (route: import("@playwright/test").Route) => {
      const url = new URL(route.request().url());
      if (url.searchParams.get("window") === "today") return route.fallback();
      const fixture = chartResponse(Number(url.searchParams.get("limit") ?? 3000));
      if (corrected) {
        refreshes += 1;
        fixture.candles[1].c = 104;
        fixture.chart_observation.request_generation += 1;
      }
      if (market === "kr") {
        const session = "UN:regular";
        return route.fulfill(json({ source: "synthetic", venue: "unified", period: "1m",
          current_bar_state: "not_expected", candles: fixture.candles,
          minute_display: { api_authority_before: end,
            minutes: fixture.candles.map(bar => ({ candle: { ts: bar.ts, open: bar.o,
              high: bar.h, low: bar.l, close: bar.c, volume: bar.v },
              session, trading_date: date, finality: "final" })),
            sessions: [{ ...completion("regular"), session }] } }));
      }
      const periodic = url.searchParams.get("validation") === "periodic";
      const response = periodic ? { ...fixture, desk_chart: { ...fixture.desk_chart,
        periodic_check: { contract: "uc4_periodic_check_v1", state: "applied", reason: "corrected",
          prior_request_generation: end, prior_api_authority_before: end,
          request_generation: end + 1, api_authority_before: end, boundary_advanced: false,
          pages: 1, tail_reached_start: first, confirmed_from: first, confirmed_to: end,
          corrected: { matched: 2, price_mismatch: corrected ? 1 : 0, api_only: 0, prior_only: 0 },
          newly_authoritative_rows: 0, journal_id: "uc5-nbars-correction" } } } : fixture;
      return route.fulfill(json(url.searchParams.get("period") === "1m" ? response : {
        ...fixture, period: "D", candles: [], count: 0, total_count: 0,
        current_bar_state: "not_expected", current_bar_ts: null, desk_chart: null, chart_observation: null,
      }));
    };
    await page.route("**/api/markets/realtime/minute-candles/cancel", route =>
      route.fulfill(json({ state: "cancelled", gate_closed: true, core_ack: true })));
    await page.route(market === "kr" ? "**/api/markets/realtime/minute-candles/*"
      : "**/api/markets/overseas/candles/*", candles);
    await page.goto(`${gateway}/trading/markets${market === "us" ? "/overseas-stock" : ""}`);
    if (isMobile) await page.locator("button[data-desk-symbol]").first().click();
    await page.locator('[data-desk-timeframe-option="1m"]').click();
    const chart = page.locator(`[data-desk-chart-code="${market === "us" ? "AAPL" : "005930"}"]`);
    await expect(chart).toHaveAttribute("data-desk-chart-count", "6");
    // Align the next ordinary candles poll/check inside the observed 30 seconds.
    await page.clock.runFor(market === "us" ? 151_000 : 31_000);
    const input = page.getByLabel("최근 N봉만 표시");
    await input.fill("5");
    await input.press("Enter");
    await input.press("Tab");
    const canvas = page.locator("[data-desk-chart-canvas]");
    await expect.poll(async () => {
      const raw = await canvas.getAttribute("data-desk-visible-logical-range");
      if (!raw) return null;
      const range = JSON.parse(raw) as { from: number; to: number };
      return { from: Number(range.from.toFixed(6)), to: Number(range.to.toFixed(6)) };
    }).toEqual({ from: 1, to: 5 });
    await expect(input).toHaveValue("5");
    const beforeGeneration = Number(await canvas.getAttribute("data-desk-candles-generation"));
    await page.evaluate(() => {
      const canvas = document.querySelector<HTMLElement>("[data-desk-chart-canvas]")!;
      const input = document.querySelector<HTMLInputElement>('[aria-label="최근 N봉만 표시"]')!;
      const snapshot = () => ({ range: canvas.dataset.deskVisibleLogicalRange, input: input.value });
      const initial = snapshot();
      const changes: ReturnType<typeof snapshot>[] = [];
      const sample = () => { const value = snapshot(); if (JSON.stringify(value) !== JSON.stringify(initial)) changes.push(value); };
      const observer = new MutationObserver(sample);
      observer.observe(canvas, { attributes: true, attributeFilter: ["data-desk-visible-logical-range"] });
      const timer = window.setInterval(sample, 50);
      (window as unknown as { __uc5Stability: unknown }).__uc5Stability = {
        initial, changes, stop: () => { observer.disconnect(); window.clearInterval(timer); sample(); },
      };
    });
    corrected = true;
    await page.clock.runFor(30_000);
    await expect.poll(() => refreshes).toBeGreaterThan(0);
    await expect.poll(async () => Number(await canvas.getAttribute("data-desk-candles-generation"))).toBeGreaterThan(beforeGeneration);
    const result = await page.evaluate(() => {
      const state = (window as unknown as { __uc5Stability: { initial: unknown; changes: unknown[]; stop: () => void } }).__uc5Stability;
      state.stop(); return { initial: state.initial, changes: state.changes };
    });
    await info.attach("N5-background-30s", { body: JSON.stringify({ market, durationMs: 30_000, refreshes, ...result }), contentType: "application/json" });
    expect(result.changes).toEqual([]);
    await expect(input).toHaveValue("5");
    await expect(chart).toHaveAttribute("data-desk-chart-count", "6");
    // A refresh also preserves the user's subsequent zoom (including input reverse sync).
    if (isMobile) await canvas.scrollIntoViewIfNeeded();
    const box = (await canvas.boundingBox())!;
    if (!isMobile) {
      await page.mouse.move(box.x + box.width / 2, box.y + 80);
      await page.mouse.wheel(0, -250);
      await expect(canvas).not.toHaveAttribute("data-desk-visible-logical-range", JSON.stringify({ from: 1, to: 5 }));
      const zoomed = await canvas.getAttribute("data-desk-visible-logical-range");
      const zoomedInput = await input.inputValue();
      const checks = refreshes;
      await page.clock.runFor(market === "us" ? 181_000 : 61_000);
      await expect.poll(() => refreshes).toBeGreaterThan(checks);
      await expect(canvas).toHaveAttribute("data-desk-visible-logical-range", zoomed!);
      await expect(input).toHaveValue(zoomedInput);
    }
  });
}


test("UC-5 fixed right edge prevents blank-space dragging and keeps N on the next bar", async ({ page, isMobile }, info) => {
  test.setTimeout(90_000);
  let count = 300;
  let requests = 0;
  const response = (limit: number, periodic: boolean) => {
    const f = chartResponse(limit);
    const boundary = first + count * 60;
    const bars = Array.from({ length: count }, (_, i) => ({ ...f.candles[0],
      ts: first + i * 60, ts_end: first + (i + 1) * 60, c: 100 + i % 3 }));
    const observation = { ...f.chart_observation, request_generation: boundary,
      api_authority_before: boundary, completed_at: boundary,
      sessions: f.chart_observation.sessions.map(session => ({ ...session,
        window_end: boundary, api_authority_before: boundary, request_generation: boundary, completed_at: boundary,
        reached_end: session.session === "regular" ? boundary : null,
        observed_one_minute_count: session.session === "regular" ? count : 0 })) };
    return { ...f, candles: bars, count, total_count: count, live_leg_rows: count,
      state_as_of: new Date(boundary * 1000).toISOString(),
      retry_at: new Date((boundary + 600) * 1000).toISOString(),
      cache: { expires_at: boundary + 600, client_ttl_sec: 30 },
      current_bar_ts: bars.at(-1)!.ts, chart_observation: observation,
      session_counts: { regular: count },
      desk_chart: { ...f.desk_chart, as_of: boundary, valid_until: boundary + 3600,
        authority: { ...f.desk_chart.authority, as_of: first + 301 * 60, valid_until: first + 301 * 60 + 30 },
        api_observation: observation, confirmed_session_counts: { regular: count },
        observed_rows: bars.map((bar, base_index) => ({ ...f.desk_chart.observed_rows[0],
          base_index, ts: bar.ts, ts_end: bar.ts_end })),
        ...(periodic ? { periodic_check: { contract: "uc4_periodic_check_v1", state: "applied",
          reason: "corrected", prior_request_generation: boundary - 60,
          prior_api_authority_before: boundary - 60, request_generation: boundary,
          api_authority_before: boundary, boundary_advanced: true, pages: 1,
          tail_reached_start: first, confirmed_from: first, confirmed_to: boundary,
          corrected: { matched: count - 1, price_mismatch: 0, api_only: 1, prior_only: 0 },
          newly_authoritative_rows: 1, journal_id: `uc5-right-edge-${count}` } } : {}) },
    };
  };
  await page.clock.setFixedTime(new Date((first + 301 * 60) * 1000));
  await page.route("**/api/markets/overseas/session-authority?*", route =>
    route.fulfill(json(response(3000, false).desk_chart.authority)));
  await page.route("**/api/markets/overseas/candles/*", route => {
    const url = new URL(route.request().url());
    const f = response(Number(url.searchParams.get("limit") ?? 3000), url.searchParams.get("validation") === "periodic");
    if (url.searchParams.get("period") !== "1m") return route.fulfill(json({ ...f,
      period: "D", candles: [], count: 0, total_count: 0, current_bar_state: "not_expected",
      current_bar_ts: null, desk_chart: null, chart_observation: null }));
    requests += 1;
    return route.fulfill(json(f));
  });
  await page.goto(`${gateway}/trading/markets/overseas-stock`);
  if (isMobile) await page.locator("button[data-desk-symbol]").first().click();
  await page.locator('[data-desk-timeframe-option="1m"]').click();
  const chart = page.locator('[data-desk-chart-code="AAPL"]');
  const canvas = page.locator("[data-desk-chart-canvas]");
  const input = page.getByLabel("최근 N봉만 표시");
  await expect(chart).toHaveAttribute("data-desk-chart-count", "300");
  const readRange = async () => {
    const raw = await canvas.getAttribute("data-desk-visible-logical-range");
    if (!raw) return null;
    const range = JSON.parse(raw) as { from: number; to: number };
    return { from: Number(range.from.toFixed(6)), to: Number(range.to.toFixed(6)) };
  };
  const measurements: unknown[] = [];
  const record = async (stage: string) => {
    await page.clock.runFor(500);
    measurements.push({ stage, range: await readRange(), input: await input.inputValue(), count, requests });
  };
  await record("default-1m");
  await input.fill("100"); await input.press("Enter"); await input.press("Tab");
  await expect.poll(readRange).toEqual({ from: 200, to: 299 });
  await expect(input).toHaveValue("100");
  await record("N100");
  if (isMobile) await canvas.scrollIntoViewIfNeeded();
  const box = (await canvas.boundingBox())!;
  const viewport = page.viewportSize()!;
  const left = Math.max(0, box.x), right = Math.min(viewport.width, box.x + box.width);
  const x = (left + right) / 2;
  const y = Math.max(40, Math.min(viewport.height - 40, box.y + box.height * 0.3));
  const distance = (right - left) * 0.42;
  const cdp = isMobile ? await page.context().newCDPSession(page) : null;
  const drag = async (dx: number) => {
    if (cdp) {
      await cdp.send("Input.dispatchTouchEvent", { type: "touchStart", touchPoints: [{ x, y, id: 1 }] });
      for (let i = 1; i <= 20; i++) await cdp.send("Input.dispatchTouchEvent", {
        type: "touchMove", touchPoints: [{ x: x + dx * i / 20, y, id: 1 }] });
      await cdp.send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] });
    } else {
      await page.mouse.move(x, y); await page.mouse.down();
      await page.mouse.move(x + dx, y, { steps: 20 }); await page.mouse.up();
    }
  };
  for (let i = 0; i < 4; i++) await drag(-distance);
  await expect.poll(readRange).toEqual({ from: 200, to: 299 });
  await expect(input).toHaveValue("100");
  await record("drag-left");
  await page.screenshot({ path: info.outputPath("fixed-right-edge.png") });
  count = 301;
  await page.clock.runFor(181_000);
  await expect(chart).toHaveAttribute("data-desk-chart-count", "301");
  await expect.poll(readRange).toEqual({ from: 201, to: 300 });
  await expect(input).toHaveValue("100");
  await record("new-bar-at-tail");
  for (let i = 0; i < 8; i++) await drag(distance);
  await page.clock.runFor(1_000);
  await expect.poll(async () => (await readRange())?.from).toBe(0);
  await record("past-edge");
  const past = await readRange();
  count = 302;
  await page.clock.runFor(181_000);
  await expect(chart).toHaveAttribute("data-desk-chart-count", "302");
  await expect.poll(readRange).toEqual(past);
  await record("new-bar-in-past");
  if (cdp) await cdp.detach();
  await info.attach("right-edge-measurements", { body: JSON.stringify({ project: info.project.name, measurements }), contentType: "application/json" });
});

// One socket flow for the two consumers of the shared chart. HTTP input remains
// unchanged while received trades add actual SDK slots after the first window.
test("UC-5 default window follows three live bars and preserves a manually viewed past range", async ({ page, isMobile }, info) => {
  test.skip(isMobile, "데스크톱 기본 창·포인터 범위 회귀");
  test.setTimeout(120_000);
  await mockQuoteStream(page);
  // Only the explicit socket frames below may open new minutes in this fixture.
  await page.route("**/api/markets/realtime/prices?*", r => r.fulfill(json({ quotes: [] })));
  const measurements: unknown[] = [];
  for (const market of ["us", "kr"] as const) {
    const us = market === "us", code = us ? "AAPL" : "005930";
    const start = Date.parse(us ? "2026-09-09T04:00:00Z" : "2026-11-04T00:00:00Z") / 1000;
    const total = us ? 837 : 300, firstCount = us ? 500 : 300;
    const date = us ? "2026-09-09" : "2026-11-04", boundary = start + total * 60;
    const sessionAt = (i: number) => !us ? "regular" : i < 240 ? "daytime" : i < 570 ? "premarket" : "regular";
    let now = boundary + 10, legacyAuxCalls = 0, finish!: () => void;
    const completed = new Promise<void>(resolve => { finish = resolve; });
    const raw = Array.from({ length: total }, (_, i) => ({ ts: start + i * 60,
      ts_end: start + (i + 1) * 60, o: 100, h: 101, l: 99, c: 100, v: 1, finality: "final" as const,
      local_date: date.replaceAll("-", ""),
      local_time: new Date((start + i * 60 - 4 * 3600) * 1000).toISOString().slice(11, 19).replaceAll(":", ""),
      local_time_end: new Date((start + (i + 1) * 60 - 4 * 3600) * 1000).toISOString().slice(11, 19).replaceAll(":", ""),
      trading_date: date, session: sessionAt(i), origin: "ls", amount: 100,
    })).filter((_, i) => !us || !((i >= 20 && i < 62) || (i >= 400 && i < 478))); // 42 earlier + 78 internal omitted minutes.
    const authority = () => ({ ...chartResponse(1680).desk_chart.authority, as_of: now,
      valid_until: now + 30, active_session: "regular", session_start_ts: start + 570 * 60 });
    const windows = (us ? [["daytime", 0, 240], ["premarket", 240, 570], ["regular", 570, total]] : [["regular", 0, total]]) as [string, number, number][];
    const observation = { ...chartResponse(1680).chart_observation, api_authority_before: boundary,
      completed_at: boundary, sessions: windows.map(([session, from, to]) => ({
        ...completion("regular"), session, trading_date: date, window_start: start + from * 60, window_end: start + to * 60,
        api_authority_before: boundary, completed_at: boundary, first_trade_ts: start + from * 60,
        reached_start: start + from * 60, reached_end: start + to * 60,
        complete: true, pagination_complete: true, session_start_reached: true,
        observed_one_minute_count: raw.filter(row => row.session === session).length,
      })) };
    const full = (limit: number) => {
      const seed = chartResponse(limit);
      return us ? { ...seed, candles: raw, count: raw.length, total_count: raw.length,
        current_bar_ts: null, current_bar_state: "not_expected", state_as_of: new Date(boundary * 1000).toISOString(),
        chart_observation: observation, session_counts: Object.fromEntries(windows.map(([session]) => [session, raw.filter(row => row.session === session).length])),
        cache: { expires_at: boundary + 600, client_ttl_sec: 30 }, retry_at: new Date((boundary + 600) * 1000).toISOString(),
        desk_chart: { ...seed.desk_chart, authority: authority(), as_of: now, valid_until: now + 30,
          api_observation: observation, confirmed_session_counts: Object.fromEntries(windows.map(([session]) => [session, raw.filter(row => row.session === session).length])),
          content_generation: hash("b"),
          rows: raw.map(bar => ({ ts: bar.ts, ts_end: bar.ts_end, trading_date: date, market_session: bar.session,
            attribution: "confirmed", kind: "own_minute", state: "final", reason: "verified_aggregate", price_basis: "receipt_trade_ohlcv_v1",
            o: bar.o, h: bar.h, l: bar.l, c: bar.c, v: bar.v, data_as_of: boundary,
            required_count: 1, verified_trade_count: 1, verified_no_trade_count: 0, source_generation: "fixture", evidence_generation: "fixture", origin: "observed" })),
          windows: windows.map(([session, from, to]) => ({ trading_date: date, session, session_start_ts: start + from * 60,
            end_ts: start + (session === "regular" ? 960 : to) * 60, calendar_generation: hash("d"), slot_generation: hash("c") })),
          observed_rows: raw.map((bar, base_index) => ({ ...seed.desk_chart.observed_rows[0], base_index,
            ts: bar.ts, ts_end: bar.ts_end, market_session: bar.session, native_verified: true, reason: "verified_aggregate", price_basis: "receipt_trade_ohlcv_v1" })),
        },
      } : { source: "history-cache:KIS", venue: "unified", period: "1m", candles: raw,
        current_bar_state: "not_expected", error: "", empty_reason: "" };
    };
    await page.clock.setFixedTime(new Date(now * 1000));
    await page.route("**/auth/status", r => new URL(r.request().url()).pathname === "/auth/status"
      ? r.fulfill({ json: { configured: true, authenticated: true, time_anchor: { anchor_id: "a".repeat(32), server_ms: now * 1000 } } }) : r.fallback());
    await page.route(`**/api/markets/watchlists/${us ? "overseas" : "domestic"}`, r => r.fulfill({ json: {
      status: "success", data: { configured: true, entries: [us
        ? { symbol: code, name: "Apple", exchange: "NAS", orderExchange: "NASD", productTypeCode: "512" }
        : { code, name: "삼성전자", exchange: "kospi" }] },
    } }));
    if (us) await page.route("**/api/markets/overseas/session-authority?*", r => r.fulfill({ json: authority() }));
    await page.route(us ? "**/api/markets/overseas/candles/*" : "**/api/markets/realtime/minute-candles/*", async r => {
      const u = new URL(r.request().url());
      if (u.pathname.endsWith("/cancel")) return r.fulfill({ json: { state: "cancelled", gate_closed: true, core_ack: true } });
      if (u.searchParams.get("window") === "today") { legacyAuxCalls++; return r.fallback(); }
      if (u.searchParams.get("period") !== "1m") return r.fallback();
      if (u.searchParams.has("to")) return r.fulfill({ json: { ...full(1680), candles: [], count: 0, desk_chart: null, chart_observation: null } });
      const f = full(Number(u.searchParams.get("limit") ?? 1680));
      if (!u.searchParams.has("acquisition")) { if (!u.searchParams.has("validation")) legacyAuxCalls++; return r.fulfill({ json: f }); }
      const continuation = u.searchParams.has("continuation");
      if (continuation) await completed;
      const partialBars = raw.slice(-firstCount);
      const desk = "desk_chart" in f ? f.desk_chart : undefined;
      const partial = us ? { candles: partialBars, count: partialBars.length, chart_observation: null,
        desk_chart: { ...desk!, api_observation: null, rows: desk!.rows.slice(-firstCount),
          observed_rows: desk!.observed_rows.slice(-firstCount).map((row, base_index) => ({ ...row, base_index })) } }
        : { candles: [], desk_chart: null, chart_observation: null };
      return r.fulfill({ json: { ...f, ...(continuation ? {} : partial),
        ...(continuation && !us ? {
          state_as_of: new Date(now * 1000).toISOString(),
          minute_display: { api_authority_before: boundary, sessions: observation.sessions,
            minutes: raw.map(b => ({ candle: { ts: b.ts, open: b.o, high: b.h, low: b.l, close: b.c, volume: b.v },
              session: "UN:regular", trading_date: date, finality: "final" })) },
          today_context: { as_of: new Date(now * 1000).toISOString(), trading_date: date,
            window: { start_ts: null, end_ts: null }, execution_windows: [],
            window_status: "calendar_unavailable", coverage_status: "partial", continuity: [] },
        } : {}),
        chart_acquisition: { contract: "minute_first_page_v1", state: continuation ? "finished" : "partial",
          acquisition_id: `default-${market}`, revision: continuation ? 2 : 1, continuation: continuation ? null : "next",
          request_generation: Number(u.searchParams.get("request_generation")), api_authority_before: boundary,
          deadline_ms: now * 1000 + 20000, provider_calls_total: continuation ? 2 : 1,
          complete: continuation, pagination_complete: continuation,
          display_rows: continuation ? [] : partialBars.map(b => ({ ts: b.ts, open: b.o, high: b.h, low: b.l, close: b.c, volume: b.v })),
        } } });
    });
    await page.setViewportSize({ width: us ? 1912 : 1440, height: 1100 });
    await page.goto(gateway + (us ? "/trading/markets/overseas-stock" : "/trading/markets"));
    if (!us) await page.locator(`[data-desk-symbol="${code}"]`).click();
    await page.locator('[data-desk-timeframe-option="1m"]').click();
    const chart = page.locator(`[data-desk-chart-code="${code}"][data-desk-chart-timeframe="1m"]`);
    const input = page.getByLabel("최근 N봉만 표시"), canvas = page.locator("[data-desk-chart-canvas]");
    const range = async () => { const r = JSON.parse((await canvas.getAttribute("data-desk-visible-logical-range"))!); return { from: +r.from.toFixed(6), to: +r.to.toFixed(6) }; };
    const record = async (stage: string) => measurements.push({ market, stage, n: await input.inputValue(), range: await range(),
      width: await canvas.evaluate(el => el.clientWidth), largestCanvasWidth: await canvas.evaluate(el => Math.max(...Array.from(el.querySelectorAll("canvas")).map(c => c.clientWidth))), httpRows: raw.length, render: await chart.getAttribute("data-desk-render-total"), official: await chart.getAttribute("data-desk-official-count") });
    await expect(input).toHaveValue("240");
    await expect.poll(range).toEqual({ from: firstCount - 240, to: firstCount - 1 }); await record("first-page");
    if (us) { await expect(chart).toHaveAttribute("data-desk-render-total", "500"); await expect(chart).toHaveAttribute("data-desk-official-count", "500"); }
    finish();
    await expect(chart).toHaveAttribute("data-desk-official-count", String(raw.length));
    if (us) { await expect(chart).toHaveAttribute("data-desk-estimated-count", "120"); await expect(page.locator('[data-desk-session-band="premarket"]')).toBeVisible(); }
    await record("continuation-before-resize");
    if (us) await page.setViewportSize({ width: 1920, height: 1100 });
    await page.waitForTimeout(350); await record("continuation-resized");
    await info.attach(`default-window-${market}-continuation`, { body: JSON.stringify(measurements), contentType: "application/json" });
    await expect(input).toHaveValue("240");
    await expect.poll(range).toEqual({ from: total - 240, to: total - 1 });
    await expect.poll(() => page.evaluate(() => (window as Window & { __uc5QuoteMock?: { count: () => number } }).__uc5QuoteMock?.count() ?? 0)).toBeGreaterThan(0);
    const emit = async (minute: number, second = 10) => {
      now = boundary + minute * 60 + second;
      await page.clock.setFixedTime(new Date(now * 1000));
      await page.evaluate(({ us, code, now }) => {
        const local = new Date((now + (us ? -4 : 9) * 3600) * 1000).toISOString();
        const kor = new Date((now + 9 * 3600) * 1000).toISOString();
        const frame = { code, market: us ? "us-nasdaq" : "kospi", feed_mode: "unified", price: 105,
          change: 1, change_pct: 1, trade_volume: 1, acc_volume: 1, open: 105, high: 105, low: 105,
          price_basis: "raw", date: local.slice(0, 10).replaceAll("-", ""), trade_time: local.slice(11, 19).replaceAll(":", ""),
          kor_date: kor.slice(0, 10).replaceAll("-", ""), kor_time: kor.slice(11, 19).replaceAll(":", ""),
          tz: us ? "America/New_York" : "Asia/Seoul", session_code: "regular", recv_ts: now * 1000, present: true };
        (window as Window & { __uc5QuoteMock?: { emit: (frame: unknown) => void } }).__uc5QuoteMock?.emit(frame);
      }, { us, code, now });
      await page.waitForTimeout(350);
    };
    await emit(0); await expect(input).toHaveValue("240"); await expect.poll(range).toEqual({ from: total - 239, to: total }); await record("new-one");
    await emit(0, 20); await expect(input).toHaveValue("240"); await expect.poll(range).toEqual({ from: total - 239, to: total }); await record("same-minute");
    await emit(1); await emit(2); await expect(input).toHaveValue("240"); await expect.poll(range).toEqual({ from: total - 237, to: total + 2 }); await record("new-three");
    const box = (await canvas.boundingBox())!;
    await page.mouse.move(box.x + box.width * .25, box.y + 80); await page.mouse.down();
    await page.mouse.move(box.x + box.width * .75, box.y + 80, { steps: 15 }); await page.mouse.up();
    await expect.poll(async () => (await range()).to).toBeLessThan(total + 2);
    const past = await range(), pastN = await input.inputValue(); await record("past");
    await emit(3); await expect.poll(range).toEqual(past); await expect(input).toHaveValue(pastN); await record("past-new-bar");
    // The initial D screen may legitimately have no minute source. Measure a
    // new auxiliary lifecycle only after this main prefix is available.
    legacyAuxCalls = 0;
    await page.evaluate(() => { Object.defineProperty(document,"visibilityState",{configurable:true,value:"hidden"});document.dispatchEvent(new Event("visibilitychange")); });
    await page.waitForTimeout(100);
    await page.evaluate(() => { Object.defineProperty(document,"visibilityState",{configurable:true,value:"visible"});document.dispatchEvent(new Event("visibilitychange")); });
    await page.getByRole("button", {name:"당일 3분봉", exact:true}).click();
    await expect(page.getByTestId("today-volume")).toHaveCount(us ? 717 : 100);
    expect(legacyAuxCalls, "the main raw prefix feeds the today curve; estimates/socket additions are excluded").toBe(0);
  }
  await info.attach("default-live-window", { body: JSON.stringify(measurements), contentType: "application/json" });
});
