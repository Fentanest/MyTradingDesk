/**
 * N15-A1 UTC 날짜 라벨 브라우저 회귀.
 *
 * 결론: 실제 미장 데스크의 D/W/M/Y 최신 라벨과 자체 크로스헤어는 UTC 거래일을
 * 보존하고, 분봉으로 갔다가 기간봉으로 돌아오면 ET/UTC 포맷터가 함께 교체된다.
 * desktop/mobile을 같은 fixture로 실행하며 skip 분기로 한쪽을 숨기지 않는다.
 * 브라우저 로컬 존과 timestamp 보정으로 정답을 만드는 방식은 기각했다.
 */

import type { Page } from "@playwright/test";
import { expect, test } from "../support/n13-offline";

const gateway = process.env.WEB_GATEWAY_URL ?? "http://127.0.0.1:18080";
const fixedNow = new Date("2026-09-03T14:00:00Z"); // 10:00 ET, regular
const dailyTs = 1_788_480_000; // 2026-09-04T00:00:00Z
const minuteTs = Date.parse("2026-09-03T13:30:00Z") / 1000; // 09:30 ET
const hash = (letter: string) => letter.repeat(64);

const json = (body: unknown) => ({
  status: 200,
  contentType: "application/json",
  body: JSON.stringify(body),
});

function candle(ts: number, period: string) {
  const minute = period.endsWith("m");
  return {
    ts,
    ...(minute ? { ts_end: ts + Number.parseInt(period, 10) * 60 } : {}),
    local_date: minute ? "20260903" : "20260904",
    local_time: minute ? "093000" : "",
    local_time_end: minute ? "093100" : "",
    trading_date: "2026-09-04",
    session: minute ? "regular" : "",
    o: 100,
    h: 103,
    l: 99,
    c: 102,
    v: 1_000,
    amount: 102_000,
    finality: "final",
  };
}

function deskChart(period: string, limit: number) {
  const width = Number.parseInt(period, 10) * 60;
  const own = [1, 3, 5, 10, 15, 30].includes(Number.parseInt(period, 10));
  const row = {
    ts: minuteTs,
    ts_end: minuteTs + width,
    trading_date: "2026-09-04",
    market_session: "regular",
    attribution: "confirmed",
    kind: own ? "own_minute" : "native",
    state: own ? "final" : "unavailable",
    reason: own ? "verified_aggregate" : "native_unverified",
    price_basis: own ? "receipt_trade_ohlcv_v1" : null,
    o: own ? 100 : null,
    h: own ? 103 : null,
    l: own ? 99 : null,
    c: own ? 102 : null,
    v: own ? 1_000 : null,
    data_as_of: own ? minuteTs + width : null,
    required_count: own ? Number.parseInt(period, 10) : null,
    verified_trade_count: own ? Number.parseInt(period, 10) : null,
    verified_no_trade_count: own ? 0 : null,
    source_generation: own ? "n15-browser-source" : null,
    evidence_generation: own ? "n15-browser-evidence" : null,
    origin: own ? "writer_receipt" : "fixture",
    ...(own ? { receipt_atoms: [{
      ts: minuteTs,
      owner_id: "owner-browser",
      flush_seq: 1,
      origin: "observed",
      state: "receipt_backed",
    }] } : {}),
  };
  return {
    schema_version: 1,
    view: "desk_all_sessions_v1",
    state: own ? "available" : "unavailable",
    reason: own ? "verified_aggregate" : "native_unverified",
    request: {
      symbol: "AAPL",
      exchange: "NAS",
      period,
      days: 1,
      to: null,
      limit,
      include_today: true,
      session: "all",
      view: "desk_all_sessions_v1",
    },
    request_generation: hash("a"),
    content_generation: own ? hash("b") : null,
    as_of: Math.floor(fixedNow.getTime() / 1_000),
    valid_until: null,
    retry_at: null,
    authority: {
      schema_version: 1,
      market: "us",
      exchange: "NAS",
      state: "open",
      reason: "verified_open",
      as_of: Math.floor(fixedNow.getTime() / 1_000),
      valid_until: Math.floor(fixedNow.getTime() / 1_000) + 30,
      active_session: "regular",
      trading_date: "2026-09-04",
      session_start_ts: minuteTs,
      calendar_state: "confirmed_open",
      basis: "confirmed",
      slot_generation: hash("c"),
      calendar_generation: hash("d"),
      authority_generation: hash("e"),
    },
    windows: [{
      trading_date: "2026-09-04",
      session: "regular",
      session_start_ts: minuteTs,
      end_ts: minuteTs + 23_400,
      calendar_generation: hash("d"),
      slot_generation: hash("c"),
    }],
    range: {
      from_ts: minuteTs,
      to_ts: minuteTs + width,
      observed_to_ts: minuteTs + width,
      trading_dates: ["2026-09-04"],
    },
    dispatch: own ? "own" : "native",
    generations: {
      calendar: hash("d"),
      slot: hash("c"),
      source: own ? "n15-browser-source" : null,
      evidence: own ? "n15-browser-evidence" : null,
      policy: null,
    },
    rows: [row],
    observed_rows: [{
      base_index: 0,
      row_content_generation: hash("f"),
      ts: minuteTs,
      ts_end: minuteTs + width,
      market_session: "regular",
      attribution: "confirmed",
      reason: "raw_source_observation",
      native_verified: false,
      price_basis: null,
    }],
    forming: null,
    confirmed_session_counts: { regular: 1 },
    unconfirmed_count: 0,
  };
}

type MissingStateMode =
  | "baseline"
  | "after"
  | "transition-regular"
  | "transition-after"
  | "closed"
  | "unknown"
  | "coverage-gap"
  | "forming-daily";
type MissingStateFixture = { mode: MissingStateMode };

function deskChartForState(period: string, limit: number, mode: MissingStateMode) {
  const base = deskChart(period, limit);
  if (mode === "transition-regular" || mode === "transition-after") {
    const afterStart = minuteTs + 23_400;
    const regularTimes = Array.from({ length: 6 }, (_, index) => minuteTs + index * 60);
    const afterTimes = Array.from({ length: 6 }, (_, index) => afterStart + index * 60);
    const times = mode === "transition-after" ? [...regularTimes, ...afterTimes] : regularTimes;
    const after = mode === "transition-after";
    const asOf = after ? afterStart + 360 : minuteTs + 360;
    return {
      ...base,
      as_of: asOf,
      valid_until: asOf + 30,
      authority: {
        ...base.authority,
        as_of: asOf,
        valid_until: asOf + 30,
        active_session: after ? "after" : "regular",
        session_start_ts: after ? afterStart : minuteTs,
        authority_generation: hash(after ? "2" : "1"),
      },
      windows: [
        { trading_date: "2026-09-04", session: "regular", session_start_ts: minuteTs, end_ts: afterStart, calendar_generation: hash("d"), slot_generation: hash("c") },
        { trading_date: "2026-09-04", session: "after", session_start_ts: afterStart, end_ts: afterStart + 14_400, calendar_generation: hash("d"), slot_generation: hash("c") },
      ],
      range: {
        from_ts: regularTimes[0],
        to_ts: times[times.length - 1] + 60,
        observed_to_ts: times[times.length - 1] + 60,
        trading_dates: ["2026-09-04"],
      },
      rows: times.map((ts, index) => ({
        ...base.rows[0],
        ts,
        ts_end: ts + 60,
        market_session: ts >= afterStart ? "after" : "regular",
        o: 100 + index,
        h: 101 + index,
        l: 99 + index,
        c: 100.5 + index,
        v: 1_000 + index,
        data_as_of: ts + 60,
        required_count: 1,
        verified_trade_count: 1,
        receipt_atoms: [{
          ts,
          owner_id: "owner-browser",
          flush_seq: index + 1,
          origin: "observed",
          state: "receipt_backed",
        }],
      })),
      observed_rows: times.map((ts, index) => ({
        base_index: index,
        row_content_generation: hash(String(index % 10)),
        ts,
        ts_end: ts + 60,
        market_session: ts >= afterStart ? "after" : "regular",
        attribution: "confirmed",
        reason: "raw_source_observation",
        native_verified: false,
        price_basis: null,
      })),
      confirmed_session_counts: after ? { regular: 6, after: 6 } : { regular: 6 },
      unconfirmed_count: 0,
    };
  }
  if (mode === "after") {
    return {
      ...base,
      authority: { ...base.authority, active_session: "after", session_start_ts: minuteTs - 60 },
      windows: [{
        trading_date: "2026-09-04",
        session: "after",
        session_start_ts: minuteTs - 60,
        end_ts: minuteTs + 3_600,
        calendar_generation: hash("d"),
        slot_generation: hash("c"),
      }],
      rows: base.rows.map((row) => ({ ...row, market_session: "after" })),
      observed_rows: base.observed_rows.map((row) => ({ ...row, market_session: "after" })),
      confirmed_session_counts: { after: 1 },
    };
  }
  if (mode === "closed" || mode === "unknown") {
    const unknown = mode === "unknown";
    return {
      ...base,
      state: "unavailable",
      reason: unknown ? "calendar_unknown" : "calendar_closed",
      content_generation: null,
      authority: {
        ...base.authority,
        state: mode,
        reason: unknown ? "calendar_unknown" : "confirmed_closed",
        active_session: null,
        trading_date: unknown ? null : "2026-09-04",
        session_start_ts: null,
        calendar_state: unknown ? "unverified" : "confirmed_closed",
        basis: unknown ? "unverified" : "confirmed",
        calendar_generation: unknown ? null : hash("d"),
        authority_generation: unknown ? null : hash("e"),
      },
      rows: base.rows.map((row) => ({
        ...row,
        state: "unavailable",
        reason: unknown ? "calendar_unknown" : "calendar_closed",
        price_basis: null,
        o: null, h: null, l: null, c: null, v: null,
      })),
    };
  }
  if (mode === "coverage-gap") {
    const times = Array.from({ length: 15 }, (_, index) => minuteTs - 420 + index * 60);
    const sessions = times.map((_, index) => index < 2 ? "daytime" : index < 7 ? "premarket" : index < 12 ? "regular" : "after");
    return {
      ...base,
      windows: [
        { trading_date: "2026-09-04", session: "daytime", session_start_ts: minuteTs - 27_000, end_ts: minuteTs - 19_800, calendar_generation: hash("d"), slot_generation: hash("c") },
        { trading_date: "2026-09-04", session: "premarket", session_start_ts: minuteTs - 19_800, end_ts: minuteTs, calendar_generation: hash("d"), slot_generation: hash("c") },
        { trading_date: "2026-09-04", session: "regular", session_start_ts: minuteTs, end_ts: minuteTs + 23_400, calendar_generation: hash("d"), slot_generation: hash("c") },
        { trading_date: "2026-09-04", session: "after", session_start_ts: minuteTs + 23_400, end_ts: minuteTs + 37_800, calendar_generation: hash("d"), slot_generation: hash("c") },
      ],
      rows: times.map((ts, index) => ({
        ...base.rows[0],
        ts,
        ts_end: ts + 60,
        market_session: sessions[index],
        state: index === 7 ? "unavailable" : "final",
        reason: index === 7 ? "receipt_missing" : "verified_aggregate",
        price_basis: index === 7 ? null : "receipt_trade_ohlcv_v1",
        o: index === 7 ? null : 100 + index,
        h: index === 7 ? null : 103 + index,
        l: index === 7 ? null : 99 + index,
        c: index === 7 ? null : 102 + index,
        v: index === 7 ? null : 1_000 + index,
      })),
      observed_rows: times.map((ts, index) => ({
        base_index: index,
        row_content_generation: hash(String(index % 10)),
        ts,
        ts_end: ts + 60,
        market_session: sessions[index],
        attribution: index === 7 ? "unconfirmed" : "confirmed",
        reason: index === 7 ? "attribution_unconfirmed" : "raw_source_observation",
        native_verified: false,
        price_basis: null,
      })),
      range: {
        from_ts: times[0],
        to_ts: times[times.length - 1] + 60,
        observed_to_ts: times[times.length - 1] + 60,
        trading_dates: ["2026-09-04"],
      },
      confirmed_session_counts: { daytime: 2, premarket: 5, regular: 4, after: 3 },
      unconfirmed_count: 1,
    };
  }
  return base;
}

function candlesForState(period: string, mode: MissingStateMode) {
  if ((mode === "transition-regular" || mode === "transition-after") && period.endsWith("m")) {
    const afterStart = minuteTs + 23_400;
    const regularTimes = Array.from({ length: 6 }, (_, index) => minuteTs + index * 60);
    const afterTimes = Array.from({ length: 6 }, (_, index) => afterStart + index * 60);
    const times = mode === "transition-after" ? [...regularTimes, ...afterTimes] : regularTimes;
    return times.map((ts, index) => ({
      ...candle(ts, period),
      ts,
      ts_end: ts + 60,
      session: ts >= afterStart ? "after" : "regular",
      o: 100 + index,
      h: 101 + index,
      l: 99 + index,
      c: 100.5 + index,
      v: 1_000 + index,
    }));
  }
  if (mode !== "coverage-gap" || !period.endsWith("m")) {
    return [candle(period.endsWith("m") ? minuteTs : dailyTs, period)];
  }
  return Array.from({ length: 15 }, (_, index) => minuteTs - 420 + index * 60)
    .map((ts, index) => ({ ...candle(ts, period), ts, ts_end: ts + 60, o: 100 + index, h: 103 + index, l: 99 + index, c: 102 + index }));
}

async function installFixtures(page: Page, periods: string[], state: MissingStateFixture = { mode: "baseline" }) {
  await page.addInitScript(() => {
    const texts: string[] = [];
    const strokes: { color: string; frame: number; points: { x: number; y: number }[] }[] = [];
    let renderFrame = 0;
    const originalRequestAnimationFrame = window.requestAnimationFrame.bind(window);
    window.requestAnimationFrame = (callback) => originalRequestAnimationFrame((time) => {
      renderFrame += 1;
      callback(time);
    });
    Object.defineProperty(window, "__n15CanvasTexts", {
      configurable: false,
      value: texts,
    });
    Object.defineProperty(window, "__n15CanvasStrokes", {
      configurable: false,
      value: strokes,
    });
    const original = CanvasRenderingContext2D.prototype.fillText;
    CanvasRenderingContext2D.prototype.fillText = function n15FillText(
      text,
      x,
      y,
      maxWidth,
    ) {
      const value = String(text);
      if (!texts.includes(value)) texts.push(value);
      if (texts.length > 500) texts.splice(0, texts.length - 500);
      return maxWidth === undefined
        ? original.call(this, text, x, y)
        : original.call(this, text, x, y, maxWidth);
    };
    const paths = new WeakMap<CanvasRenderingContext2D, { x: number; y: number }[]>();
    const originalBeginPath = CanvasRenderingContext2D.prototype.beginPath;
    const originalMoveTo = CanvasRenderingContext2D.prototype.moveTo;
    const originalLineTo = CanvasRenderingContext2D.prototype.lineTo;
    const originalStroke = CanvasRenderingContext2D.prototype.stroke;
    CanvasRenderingContext2D.prototype.beginPath = function n15BeginPath() {
      paths.set(this, []);
      return originalBeginPath.call(this);
    };
    CanvasRenderingContext2D.prototype.moveTo = function n15MoveTo(x, y) {
      paths.set(this, [{ x, y }]);
      return originalMoveTo.call(this, x, y);
    };
    CanvasRenderingContext2D.prototype.lineTo = function n15LineTo(x, y) {
      const points = paths.get(this) ?? [];
      points.push({ x, y });
      paths.set(this, points);
      return originalLineTo.call(this, x, y);
    };
    CanvasRenderingContext2D.prototype.stroke = function n15Stroke(path?: Path2D) {
      const points = paths.get(this) ?? [];
      if (points.length >= 2) strokes.push({ color: String(this.strokeStyle), frame: renderFrame, points: points.slice() });
      return path === undefined ? originalStroke.call(this) : originalStroke.call(this, path);
    };
  });
  await page.route("**/api/markets/realtime/prices?*", async (route) => {
    await route.fulfill(json({
      source: "n15-a1",
      quotes: [{
        code: "AAPL",
        market: "US",
        price: 102,
        change: 2,
        change_pct: 2,
        trade_volume: 1,
        acc_volume: 1_000,
        open: 100,
        high: 103,
        low: 99,
        session: state.mode === "after" ? "after" : "regular",
        recv_ts: minuteTs * 1000,
        present: true,
      }],
    }));
  });
  await page.route("**/api/markets/overseas/session-authority?*", async (route) => {
    await route.fulfill(json(deskChartForState("1m", 3000, state.mode).authority));
  });
  await page.route("**/api/markets/overseas/candles/*", async (route) => {
    const url = new URL(route.request().url());
    const period = url.searchParams.get("period") ?? "D";
    const ts = period.endsWith("m") ? minuteTs : dailyTs;
    const limit = Number(url.searchParams.get("limit") ?? 3000);
    periods.push(period);
    const chart = deskChartForState(period, limit, state.mode);
    if (url.searchParams.get("validation") === "periodic" && period.endsWith("m")) Object.assign(chart, { periodic_check: {
      contract: "uc4_periodic_check_v1", state: "full_recompletion", reason: "fixture_recompletion",
      prior_request_generation: null, prior_api_authority_before: null, request_generation: chart.as_of * 1000000,
      api_authority_before: chart.as_of, boundary_advanced: true, pages: 1,
      confirmed_from: chart.range.from_ts, confirmed_to: chart.range.to_ts,
      corrected: { matched: 0, price_mismatch: 0, api_only: chart.rows.length, prior_only: 0 },
      newly_authoritative_rows: chart.rows.length, journal_id: "fixture-after-recompletion",
    } });
    const bars = candlesForState(period, state.mode);
    const formingDaily = state.mode === "forming-daily" && !period.endsWith("m");
    await route.fulfill(json({
      source: "n15-a1",
      symbol: "AAPL",
      exchange: "NAS",
      exchcd: "82",
      period,
      timezone: "America/New_York",
      session: "all",
      session_counts: period.endsWith("m") ? { regular: 1 } : {},
      session_exact: true,
      bar_labeling: "interval_start",
      total_count: bars.length,
      truncated: false,
      stale: false,
      error: "",
      empty_reason: "",
      count: bars.length,
      current_bar_state: formingDaily ? "missing_retryable" : "present",
      current_bar_ts: ts,
      expected_bucket: "2026-09-04",
      state_as_of: fixedNow.toISOString(),
      retry_at: "2030-01-01T00:00:00Z",
      current_bar_source: "n15-a1-fixture",
      trading_date: "2026-09-04",
      expected_source_axis: "official_regular",
      live_leg_outcome: "bars",
      live_leg_rows: 1,
      current_bar_finality: "final",
      cache: { expires_at: 2_000_000_000, client_ttl_sec: 300 },
      candles: bars,
      ...(formingDaily && url.searchParams.has("forming") ? { session_forming: {
        contract: "uc2_session_forming_v1", gateway_contract: "uc2_session_forming_v1", schema_version: 1,
        served_at: fixedNow.getTime() / 1000, served_at_ms: fixedNow.getTime(),
        identity: { schema: 1, symbol: "AAPL", period: "D", trading_date: "2026-09-04",
          session_code: "regular", session_start_ts: minuteTs, authority_generation: hash("e") },
        identity_key: `2026-09-04:regular:${minuteTs}`, discard_previous: true,
        as_of: fixedNow.getTime() / 1000, request_generation: fixedNow.getTime() / 1000,
        active_session: "regular", session_state: "open", trading_date: "2026-09-04",
        next_boundary_ts: minuteTs + 23400, attachment: "eligible", forming_bar: null,
        state: "unavailable", reason: "provider_captured_at_unreported",
        bar_kind: "provider_unsettled", price_basis: "official_regular",
        window_start: minuteTs, window_end: fixedNow.getTime() / 1000,
        observed_one_minute_count: null, verified_no_trade_count: null, required_prefix_count: null,
        evidence_generation: null, data_as_of: null, data_as_of_reason: "provider_asof_unknown",
        observed_at: fixedNow.getTime() / 1000, valid_until: fixedNow.getTime() / 1000 + 600,
        retry_at: fixedNow.getTime() / 1000 + 600, calendar_generation: hash("d"), slot_generation: hash("c"),
        diagnostics: null, supply: { source: "g3204", state: "unknown", reason: null,
          window_id: null, window_start: null, window_end: null, policy_revision: null },
      } } : {}),
      ...(period.endsWith("m") ? { desk_chart: chart } : {}),
    }));
  });
}

async function canvasTexts(page: Page) {
  return page.evaluate(() =>
    ((window as Window & { __n15CanvasTexts?: string[] }).__n15CanvasTexts ?? []).slice(),
  );
}

async function clearCanvasTexts(page: Page) {
  await page.evaluate(() => {
    const texts = (window as Window & { __n15CanvasTexts?: string[] }).__n15CanvasTexts;
    if (texts) texts.length = 0;
  });
}

async function clearCanvasStrokes(page: Page) {
  await page.evaluate(() => {
    const strokes = (window as Window & { __n15CanvasStrokes?: unknown[] }).__n15CanvasStrokes;
    if (strokes) strokes.length = 0;
  });
}

async function ma5StrokePaths(page: Page) {
  return page.evaluate(() => {
    const strokes = (window as Window & {
      __n15CanvasStrokes?: { color: string; frame: number; points: { x: number; y: number }[] }[];
    }).__n15CanvasStrokes ?? [];
    const ma5 = strokes.filter((stroke) =>
      stroke.color.toLowerCase() === "#b45309" || stroke.color === "rgb(180, 83, 9)",
    );
    const latestFrame = Math.max(-1, ...ma5.map((stroke) => stroke.frame));
    return ma5.filter((stroke) => stroke.frame === latestFrame);
  });
}

async function openDesk(page: Page, isMobile: boolean) {
  await page.goto(`${gateway}/trading/markets/overseas-stock`, {
    waitUntil: "domcontentloaded",
  });
  if (isMobile) {
    const first = page.locator("button[data-desk-symbol]").first();
    await expect(first).toBeVisible();
    await first.click();
    await expect(page.getByTestId("desk-mobile-symbol")).toBeVisible();
  } else {
    await expect(page.locator('[data-desk-selected-code="AAPL"]')).toBeVisible();
  }
  const chart = page.locator('[data-desk-chart-code="AAPL"]');
  await expect(chart).toHaveAttribute("data-desk-chart-count", "1");
  return chart;
}

async function captureMissingState(page: Page, isMobile: boolean, state: string) {
  const zone = await page.evaluate(() => Intl.DateTimeFormat().resolvedOptions().timeZone);
  const device = isMobile ? "mobile" : "desktop";
  const screenshot = `${process.env.N13_ARTIFACT_DIR}/n15/${device}/${zone.replaceAll("/", "-")}-w-n15-d-${state}.png`;
  await page.screenshot({ path: screenshot, fullPage: true });
  return screenshot;
}

async function expectChartTimeSurfaces(
  page: Page,
  isMobile: boolean,
  expectedLabel: string,
  expectedTick: string,
) {
  const viewport = page.locator("[data-desk-chart-viewport]");
  const readout = page.locator("[data-desk-chart-crosshair]");
  const box = await viewport.boundingBox();
  expect(box).not.toBeNull();
  if (!box) return;

  // 직전 생성/applyOptions 렌더가 실제 tickMarkFormatter 산출을 canvas에 썼다.
  await expect.poll(() => canvasTexts(page)).toContain(expectedTick);
  await clearCanvasTexts(page);
  let found = false;
  const y = box.y + Math.min(80, box.height / 4);
  const candidates = [0.5, 0.45, 0.55, 0.4, 0.6, 0.35, 0.65, 0.3, 0.7]
    .map((fraction) => box.x + box.width * fraction);
  const cdp = isMobile ? await page.context().newCDPSession(page) : null;
  for (const x of candidates) {
    if (cdp) {
      await cdp.send("Input.dispatchTouchEvent", {
        type: "touchStart",
        touchPoints: [{ x, y, id: 1 }],
      });
      await page.waitForTimeout(300);
      await cdp.send("Input.dispatchTouchEvent", {
        type: "touchMove",
        touchPoints: [{ x: x + 1, y, id: 1 }],
      });
    } else {
      await page.mouse.move(x, y);
    }
    const value = await readout.textContent();
    if (cdp) {
      await cdp.send("Input.dispatchTouchEvent", { type: "touchEnd", touchPoints: [] });
    }
    if (value?.includes(expectedLabel)) {
      found = true;
      break;
    }
  }
  expect(found, `커스텀 크로스헤어에 ${expectedLabel}가 표시되어야 한다`).toBeTruthy();
  await expect.poll(() => canvasTexts(page)).toContain(expectedLabel);
}

test("N15 A1 desktop/mobile에서 UTC 기간봉과 ET 분봉 라벨을 양방향 유지한다", async ({
  page,
  isMobile,
}, testInfo) => {
  await page.clock.setFixedTime(fixedNow);
  const requestedPeriods: string[] = [];
  await installFixtures(page, requestedPeriods);

  await page.goto(`${gateway}/trading/markets/overseas-stock`, {
    waitUntil: "domcontentloaded",
  });
  if (isMobile) {
    const first = page.locator("button[data-desk-symbol]").first();
    await expect(first).toBeVisible();
    await first.click();
    await expect(page.getByTestId("desk-mobile-symbol")).toBeVisible();
  }

  const chart = page.locator('[data-desk-chart-code="AAPL"]');
  await expect(chart).toHaveAttribute("data-desk-chart-timeframe", "D");
  await expect(chart).toHaveAttribute("data-desk-chart-latest", String(dailyTs));
  await expectChartTimeSurfaces(page, Boolean(isMobile), "2026-09-04", "4일");

  for (const period of ["W", "M", "Y"]) {
    await clearCanvasTexts(page);
    await page.locator(`[data-desk-timeframe-option="${period}"]`).click();
    await expect(chart).toHaveAttribute("data-desk-chart-timeframe", period);
    await expect(chart).toHaveAttribute("data-desk-chart-latest", String(dailyTs));
    await expectChartTimeSurfaces(page, Boolean(isMobile), "2026-09-04", "4일");
  }

  await clearCanvasTexts(page);
  await page.locator('[data-desk-timeframe-option="1m"]').click();
  await expect(chart).toHaveAttribute("data-desk-chart-timeframe", "1m");
  await expect(chart).toHaveAttribute("data-desk-chart-latest", String(minuteTs));
  await expect(chart).toHaveAttribute("data-desk-evidence-unavailable-count", "0");
  await expectChartTimeSurfaces(page, Boolean(isMobile), "2026-09-03 09:30", "09:30");
  await expect(page.locator("[data-desk-us-candle-basis-note]")).toHaveText(
    "지난 봉은 정규장 기준 · 오늘은 현재 세션 · 분봉은 모든 세션",
  );

  // UC-5 permits exact-grid 60m. Generic 1m receipts still cannot activate native 120m.
  await page.locator('[data-desk-timeframe-option="120m"]').click();
  await expect(chart).toHaveAttribute("data-desk-chart-timeframe", "120m");
  await expect(chart).toHaveAttribute("data-desk-evidence-unavailable-count", "1");
  const oneMinuteRequestsBeforeWarmHit = requestedPeriods.filter((period) => period === "1m").length;
  await page.locator('[data-desk-timeframe-option="1m"]').click();
  await expect(chart).toHaveAttribute("data-desk-chart-timeframe", "1m");
  // Controlled minute selections issue a fresh read (also on main19e34d81).
  await expect.poll(() => requestedPeriods.filter((period) => period === "1m").length).toBe(oneMinuteRequestsBeforeWarmHit + 1);
  await expect(chart).toHaveAttribute("data-desk-chart-latest", String(minuteTs));

  // 모바일 셸에는 테마 전환 컨트롤이 없다. 실제 재적용 경로가 존재하는 desktop에서
  // theme applyOptions를 검증하고, mobile은 위 actual canvas/touch 계약을 유지한다.
  if (!isMobile) {
    const root = page.locator("[data-testid='market-desk']");
    const themeBefore = await root.getAttribute("data-theme");
    const themeToggle = page.getByRole("button", { name: themeBefore === "light" ? "다크" : "라이트", exact: true });
    await expect(themeToggle).toBeVisible();
    await clearCanvasTexts(page);
    await themeToggle.click();
    await expect.poll(() => root.getAttribute("data-theme")).not.toBe(themeBefore);
    await expectChartTimeSurfaces(page, false, "2026-09-03 09:30", "09:30");
  }

  await clearCanvasTexts(page);
  await page.locator('[data-desk-timeframe-option="D"]').click();
  await expect(chart).toHaveAttribute("data-desk-chart-timeframe", "D");
  await expect(chart).toHaveAttribute("data-desk-chart-latest", String(dailyTs));
  await expectChartTimeSurfaces(page, Boolean(isMobile), "2026-09-04", "4일");
  expect(requestedPeriods).toEqual(expect.arrayContaining(["D", "W", "M", "Y", "1m"]));

  const zone = await page.evaluate(() => Intl.DateTimeFormat().resolvedOptions().timeZone);
  expect(["UTC", "Asia/Seoul", "America/New_York", "Pacific/Kiritimati"]).toContain(zone);
  const device = isMobile ? "mobile" : "desktop";
  const run = (process.env.N15_SCREENSHOT_RUN ?? "run").replaceAll(/[^a-zA-Z0-9_.-]/g, "-");
  const screenshot = `${process.env.N13_ARTIFACT_DIR}/n15/${device}/${zone.replaceAll("/", "-")}-${run}.png`;
  await page.screenshot({ path: screenshot, fullPage: true });
  await testInfo.attach("n15-final-screen", { path: screenshot, contentType: "image/png" });
});

test("N15 B/C/F 세션 전환·closed/unknown·경계·공백 상태를 보존한다", async ({
  page,
  isMobile,
}, testInfo) => {
  await page.clock.install({ time: fixedNow });
  const requestedPeriods: string[] = [];
  const state: MissingStateFixture = { mode: "transition-regular" };
  await installFixtures(page, requestedPeriods, state);

  let chart = await openDesk(page, Boolean(isMobile));
  await page.locator('[data-desk-timeframe-option="1m"]').click();
  await expect(chart).toHaveAttribute("data-desk-active-session", "regular");
  await expect(chart).toHaveAttribute("data-desk-chart-count", "6");
  await expect(chart).toHaveAttribute("data-desk-chart-from", String(minuteTs));
  await expect(chart).toHaveAttribute("data-desk-ma5-point-count", "2");
  const visibleBars = page.getByRole("spinbutton", { name: "최근 N봉만 표시" });
  await visibleBars.fill("5");
  await visibleBars.press("Enter");
  await visibleBars.press("Tab");
  await expect(visibleBars).toHaveValue("5");
  const canvas = page.locator("[data-desk-chart-canvas]");
  await expect(canvas).toHaveAttribute("data-desk-visible-logical-range", JSON.stringify({ from: 1, to: 5 }));
  // Observe the applied scale through regular -> unknown -> after, including
  // each animation frame. A later correction cannot hide an intermediate fit.
  await page.evaluate(() => {
    const canvas = document.querySelector<HTMLElement>("[data-desk-chart-canvas]")!;
    const input = document.querySelector<HTMLInputElement>('[aria-label="최근 N봉만 표시"]')!;
    const changes: unknown[] = [];
    let last = "";
    const sample = () => {
      const value = JSON.stringify({ range: canvas.dataset.deskVisibleLogicalRange, input: input.value });
      if (last !== value) { changes.push(JSON.parse(value)); last = value; }
    };
    const observer = new MutationObserver(sample);
    observer.observe(canvas, { attributes: true, attributeFilter: ["data-desk-visible-logical-range"] });
    const timer = window.setInterval(sample, 16);
    sample();
    (window as unknown as { __nbars2: unknown }).__nbars2 = {
      changes, stop: () => { observer.disconnect(); window.clearInterval(timer); sample(); },
    };
  });
  await page.clock.runFor(30_000);
  await expect(canvas).toHaveAttribute("data-desk-visible-logical-range", JSON.stringify({ from: 1, to: 5 }));

  // The authority changes while the component stays mounted. The next normal
  // candle poll must extend the all-session history instead of replacing it
  // with the narrower current session or resetting the user's visible range.
  state.mode = "transition-after";
  const nextMinutePoll = page.waitForResponse((response) => {
    const url = response.url();
    return url.includes("/api/markets/overseas/candles/AAPL") && url.includes("period=1m");
  });
  await page.clock.fastForward(181_000);
  await nextMinutePoll;
  await expect(chart).toHaveAttribute("data-desk-active-session", "after");
  await expect(chart).toHaveAttribute("data-desk-authority-state", "open");
  await expect(chart).toHaveAttribute("data-desk-chart-count", "12");
  await expect(chart).toHaveAttribute("data-desk-chart-from", String(minuteTs));
  await expect(chart).toHaveAttribute("data-desk-chart-latest", String(minuteTs + 23_400 + 300));
  await expect(chart).toHaveAttribute("data-desk-ma5-point-count", "4");
  await expect(visibleBars).toHaveValue("5");
  await expect(canvas).toHaveAttribute("data-desk-visible-logical-range", JSON.stringify({ from: 7, to: 11 }));
  await page.clock.runFor(30_000);
  const observations = await page.evaluate(() => {
    const state = (window as unknown as { __nbars2: { changes: {range:string;input:string}[]; stop:()=>void } }).__nbars2;
    state.stop(); return state.changes;
  });
  await testInfo.attach("N5-session-30s-before-after", {body:JSON.stringify(observations),contentType:"application/json"});
  expect(observations).toEqual([
    { range: JSON.stringify({ from: 1, to: 5 }), input: "5" },
    { range: JSON.stringify({ from: 7, to: 11 }), input: "5" },
  ]);
  await testInfo.attach("n15-session-transition", {
    path: await captureMissingState(page, Boolean(isMobile), "session-transition-after"),
    contentType: "image/png",
  });
  // The transition poll intentionally advances past the fixture's 30-second
  // authority lease. Restore the common fixture instant before the independent
  // closed/unknown/gap/daily cases below.
  await page.clock.setFixedTime(fixedNow);

  state.mode = "closed";
  chart = await openDesk(page, Boolean(isMobile));
  await page.locator('[data-desk-timeframe-option="1m"]').click();
  await expect(chart).toHaveAttribute("data-desk-authority-state", "closed");
  await expect(chart).toHaveAttribute("data-desk-active-session", "");
  await testInfo.attach("n15-closed", {
    path: await captureMissingState(page, Boolean(isMobile), "closed"),
    contentType: "image/png",
  });

  state.mode = "unknown";
  chart = await openDesk(page, Boolean(isMobile));
  await page.locator('[data-desk-timeframe-option="1m"]').click();
  await expect(chart).toHaveAttribute("data-desk-authority-state", "unknown");
  await expect(chart).toHaveAttribute("data-desk-active-session", "");
  await testInfo.attach("n15-unknown", {
    path: await captureMissingState(page, Boolean(isMobile), "unknown"),
    contentType: "image/png",
  });

  state.mode = "coverage-gap";
  await clearCanvasStrokes(page);
  chart = await openDesk(page, Boolean(isMobile));
  await page.locator('[data-desk-timeframe-option="1m"]').click();
  await expect(page.locator("[data-desk-session-band]")).toHaveCount(4);
  await expect(chart).toHaveAttribute("data-desk-evidence-unavailable-count", "1");
  await expect(chart).toHaveAttribute("data-desk-gap-count", "1");
  await visibleBars.fill("15");
  await visibleBars.press("Enter");
  await expect(visibleBars).toHaveValue("15");
  await expect(chart).toHaveAttribute("data-desk-indicator-gap-safe", "true");
  await expect(chart).toHaveAttribute("data-desk-ma5-point-count", "6");
  await expect(chart).toHaveAttribute("data-desk-ma5-segment-count", "2");
  await expect(chart).toHaveAttribute("data-desk-indicator-gap-break-count", "1");
  await expect.poll(async () => {
    const paths = await ma5StrokePaths(page);
    const rendered = paths.filter((path) => path.points.length >= 3);
    return rendered.filter((path) => {
      const xs = path.points.map((point) => point.x);
      return Math.max(...xs) - Math.min(...xs) > 0;
    }).length;
  }).toBeGreaterThanOrEqual(2);
  const ma5Paths = (await ma5StrokePaths(page))
    .filter((path) => path.points.length >= 3)
    .map((path) => {
      const xs = path.points.map((point) => point.x);
      const adjacentDx = xs.slice(1).map((x, index) => Math.abs(x - xs[index]));
      return { minX: Math.min(...xs), maxX: Math.max(...xs), adjacentDx };
    })
    .filter((path) => path.maxX > path.minX)
    .sort((left, right) => left.minX - right.minX);
  expect(ma5Paths).toHaveLength(2);
  expect(ma5Paths[0].maxX).toBeLessThan(ma5Paths[1].minX);
  const normalStep = Math.max(...ma5Paths.flatMap((path) => path.adjacentDx));
  expect(normalStep).toBeLessThan(ma5Paths[1].minX - ma5Paths[0].maxX);
  await testInfo.attach("n15-ma5-gap-stroke-proof", {
    body: JSON.stringify({ paths: ma5Paths, crossingSegments: 0 }, null, 2),
    contentType: "application/json",
  });
  await expect(page.locator("[data-desk-chart-evidence-unavailable]")).toBeVisible();
  await testInfo.attach("n15-coverage-gap", {
    path: await captureMissingState(page, Boolean(isMobile), "coverage-gap"),
    contentType: "image/png",
  });

  state.mode = "forming-daily";
  chart = await openDesk(page, Boolean(isMobile));
  await expect(chart).toHaveAttribute("data-desk-chart-timeframe", "D");
  await expect(chart).toHaveAttribute("data-desk-session-forming-state", "unavailable");
  await expect(chart).toHaveAttribute("data-desk-session-forming-kind", "provider_unsettled");
  await expect(page.locator("[data-desk-session-forming]")).toContainText("오늘 칸 · 일봉 조회 실패");
  await testInfo.attach("n15-forming-daily", {
    path: await captureMissingState(page, Boolean(isMobile), "forming-daily"),
    contentType: "image/png",
  });
});


test("N15 explicit manual past range survives the session data replacement", async ({ page, isMobile }, info) => {
  await page.clock.install({ time: fixedNow });
  const state: MissingStateFixture = { mode: "transition-regular" };
  await installFixtures(page, [], state);
  await openDesk(page, Boolean(isMobile));
  await page.locator('[data-desk-timeframe-option="1m"]').click();
  const chart = page.locator('[data-desk-chart-code="AAPL"]');
  const canvas = page.locator("[data-desk-chart-canvas]");
  await expect(chart).toHaveAttribute("data-desk-chart-count", "6");
  const input = page.getByLabel("최근 N봉만 표시");
  await input.fill("5"); await input.press("Enter"); await input.press("Tab");
  const box = (await canvas.boundingBox())!;
  await page.mouse.move(box.x + box.width * 0.4, box.y + 80);
  await page.mouse.down();
  await page.mouse.move(box.x + box.width * 0.8, box.y + 80, { steps: 15 });
  await page.mouse.up();
  await page.clock.runFor(500);
  await expect.poll(async () => JSON.parse((await canvas.getAttribute("data-desk-visible-logical-range"))!).to).toBeLessThan(5);
  const range = await canvas.getAttribute("data-desk-visible-logical-range");
  const n = await input.inputValue();
  state.mode = "transition-after";
  await page.clock.fastForward(181_000);
  await expect(chart).toHaveAttribute("data-desk-chart-count", "12");
  await expect(canvas).toHaveAttribute("data-desk-visible-logical-range", range!);
  await expect(input).toHaveValue(n);
  await info.attach("manual-range", { body: JSON.stringify({range,input:n}), contentType:"application/json" });
});


test("N15 symbol and timeframe changes keep the existing default window policy", async ({ page, isMobile }) => {
  await page.clock.install({ time: fixedNow });
  await installFixtures(page, [], { mode: "transition-regular" });
  await page.route("**/api/markets/watchlists/overseas", route => route.fulfill(json({
    status: "success", data: { market: "overseas", configured: true, count: 2,
      entries: ["AAPL", "IBM"].map(symbol => ({ symbol, name: symbol, exchange: "NAS",
        orderExchange: "NASD", productTypeCode: "512", realtimeKey: symbol })) },
  })));
  await openDesk(page, Boolean(isMobile));
  await page.locator('[data-desk-timeframe-option="1m"]').click();
  const input = page.getByLabel("최근 N봉만 표시");
  await expect(input).toHaveValue("6");
  await input.fill("5"); await input.press("Enter"); await input.press("Tab");
  await page.locator('[data-desk-timeframe-option="5m"]').click();
  await expect(input).toHaveValue("2");
  await page.locator('[data-desk-timeframe-option="1m"]').click();
  await expect(input).toHaveValue("6");
  await input.fill("5"); await input.press("Enter"); await input.press("Tab");
  // 모바일은 상세에서 목록으로 돌아가 종목을 다시 고른다.
  const pickSymbol = async (symbol: string) => {
    if (isMobile) await page.getByRole("button", { name: "관심 종목으로 돌아가기" }).click();
    await page.locator(`button[data-desk-symbol="${symbol}"]`).click();
  };
  await pickSymbol("IBM");
  await expect(input).toHaveValue("6");
  await pickSymbol("AAPL");
  await expect(input).toHaveValue("6");
});
