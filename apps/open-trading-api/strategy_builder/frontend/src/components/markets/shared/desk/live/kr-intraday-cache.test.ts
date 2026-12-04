import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { unavailablePersistenceCoverage } from "@/lib/api/n7s9-lrh";
import { krDeskLiveAdapter } from "./kr";
import { DeskMinuteSource } from "./minute-source";
import { todayPlot } from "./today-intraday";
import { intradayVolumeBarWidth } from "../DeskFeaturePanels";

test("shared KR 1m source projects the same 3m rows as Core", async (t) => {
  const minuteSource = new DeskMinuteSource("kr");
  const ctx = { code: "005930", session: "J", timeframe: "1m", minuteSource } as const;
  t.after(minuteSource.activate(ctx));
  const start = Date.parse("2026-10-02T00:00:00Z") / 1000;
  // Keep these received rows and expected buckets in sync with Core tests/planning.rs.
  const candles = [
    { ts: start, o: 80, h: 150, l: 50, c: 75, v: 0 },
    { ts: start + 120, o: 100, h: 106, l: 98, c: 104, v: 7 },
    { ts: start + 180, o: 104, h: 110, l: 103, c: 109, v: 5 },
    { ts: start + 240, o: 109, h: 113, l: 101, c: 107, v: 3 },
    { ts: start + 360, o: 107, h: 120, l: 90, c: 108, v: 0 },
  ];
  minuteSource.offer(ctx, { market: "kr", value: {
    source: "history-cache:KIS", venue: "krx", period: "1m", error: "", candles,
    aftermarket_support: null, persistenceCoverage: unavailablePersistenceCoverage("fixture"),
    minute_display: { api_authority_before: start + 600, sessions: [], minutes: [] },
    today_context: {
      trading_date: "2026-10-02", as_of: "2026-10-02T00:10:00Z",
      window: { start_ts: start, end_ts: start + 23400 },
      execution_windows: [{ venue: "krx", window_ref: "regular", start_ts: start, end_ts: start + 22800, emission: "Continuous" }],
      window_status: "available", coverage_status: "partial",
    },
  } });
  const { overlay } = await krDeskLiveAdapter.fetchIntraday!(ctx);
  assert.deepEqual(overlay.intraday?.points?.map(({ ts, plotTs, open, high, low, value, volume }) =>
    [ts, plotTs, open, high, low, value, volume]), [
    [start, start, 100, 106, 98, 104, 7],
    [start + 180, start + 180, 104, 113, 101, 107, 8],
    [start + 360, start + 360, 108, 108, 108, 108, 0],
  ]);
});

// Astra P3C-R2: use the actual adapter and the line/volume consumers.
test("cache gap stays disconnected with finite volume width and server time bounds", async (t) => {
  const originalFetch = globalThis.fetch;
  t.after(() => { globalThis.fetch = originalFetch; });
  const ts = Date.parse("2026-10-02T09:00:00+09:00") / 1000;
  const response = {
    source: "history-cache:KIS", venue: "krx", period: "3m", error: "",
    cache_health: "gap", cache_verified: true, empty_reason: "시세 캐시 미확보: gap",
    as_of: "2026-10-02T01:00:00Z", trading_date: "2026-10-02",
    continuity: [{ ts: ts + 180, state: "gap" }],
    candles: [
      { ts, o: 100, h: 101, l: 99, c: 100, v: 10 },
      { ts: ts + 3600, o: 100, h: 101, l: 99, c: 101, v: 20 },
    ],
  };
  const fetchPatch = async (payload: unknown) => {
    globalThis.fetch = async () => new Response(JSON.stringify(payload));
    return krDeskLiveAdapter.fetchIntraday!({ code: "005930", session: "J", timeframe: "D" });
  };
  // Keep the reviewer's original missing-window counterexample intact.
  const missing = (await fetchPatch(response)).overlay.intraday!;
  assert.equal(missing.points![1].gapBefore, true);
  assert.equal(todayPlot(missing.points!, missing.today, (v) => v).paths.length, 2);
  assert.doesNotMatch(intradayVolumeBarWidth(missing.points![0], missing.today!.startTs!, missing.today!.endTs!).width, /Infinity|NaN/);
  assert.equal(missing.today!.status, "calendar_unavailable");
  assert.equal(missing.today!.startTs, null);

  const intraday = (await fetchPatch({ ...response,
    window: { start_ts: ts, end_ts: ts + 23400 },
    execution_windows: [{ venue: "krx", window_ref: "regular", start_ts: ts, end_ts: ts + 22800, emission: "Continuous" }],
    window_status: "partial", coverage_status: "partial",
  })).overlay.intraday!;
  const plot = todayPlot(intraday.points!, intraday.today, (v) => v);
  assert.equal(plot.paths.length, 2, "missing hour must not be drawn as a continuous line");
  assert.equal(plot.x(1), 3600 / 23400 * 100, "use server session bounds rather than observed endpoints");
  assert.equal(intraday.today!.endTs, ts + 23400);
  assert.equal(intraday.today!.coverage, "partial");
  assert.equal(intraday.today!.status, "partial");
  assert.doesNotMatch(intradayVolumeBarWidth(intraday.points![0], intraday.today!.startTs!, intraday.today!.endTs!).width, /Infinity|NaN/);
});

// Astra P3C-R4: opening_auction and regular share the 09:00 boundary.
test("merged opening print preserves the first regular three-minute interval", async (t) => {
  const originalFetch = globalThis.fetch;
  t.after(() => { globalThis.fetch = originalFetch; });
  const ts = Date.parse("2026-10-02T09:00:00+09:00") / 1000;
  globalThis.fetch = async () => new Response(JSON.stringify({
    source: "history-cache:KIS", venue: "krx", period: "3m", error: "",
    cache_health: "healthy", cache_verified: true,
    as_of: "2026-10-02T01:00:00Z", trading_date: "2026-10-02",
    window: { start_ts: ts, end_ts: ts + 23400 },
    window_status: "available", coverage_status: "complete",
    execution_windows: [
      { venue: "krx", window_ref: "opening_auction", start_ts: ts, end_ts: ts, emission: "SinglePrintAtBoundary" },
      { venue: "krx", window_ref: "regular", start_ts: ts, end_ts: ts + 22800, emission: "Continuous" },
      { venue: "krx", window_ref: "closing_auction", start_ts: ts + 23400, end_ts: ts + 23400, emission: "SinglePrintAtBoundary" },
    ],
    candles: [
      { ts, o: 100, h: 102, l: 99, c: 101, v: 10 },
      { ts: ts + 180, o: 101, h: 102, l: 100, c: 102, v: 20 },
      { ts: ts + 23400, o: 102, h: 102, l: 102, c: 102, v: 5 },
    ],
  }));
  const intraday = (await krDeskLiveAdapter.fetchIntraday!({ code: "005930", session: "J", timeframe: "D" })).overlay.intraday!;
  const first = intraday.points![0];
  assert.equal(first.plotTs, ts);
  assert.equal(first.tsEnd, ts + 180, "opening print is merged into the first regular slot");
  assert.equal(intradayVolumeBarWidth(first, ts, ts + 23400).width, `${180 / 23400 * 100}%`);
  const closing = intraday.points![2];
  assert.equal(closing.tsEnd, closing.plotTs, "standalone closing print keeps zero duration");
  assert.equal(intradayVolumeBarWidth(closing, ts, ts + 23400).width, "2px");
});

test("confirmed closed day keeps null window, unavailable coverage and holiday reason; unknown stays unknown", async t => {
  const original = globalThis.fetch;
  t.after(() => { globalThis.fetch = original; });
  const response = { source: "wts-calendar", venue: "krx", period: "3m", error: "", candles: [],
    as_of: "2026-11-01T03:00:00Z", state_as_of: "2026-11-01T03:00:00Z", trading_date: "2026-11-01",
    window: { start_ts: null, end_ts: null }, execution_windows: [],
    window_status: "closed_day", coverage_status: "unavailable", empty_kind: "window", empty_reason: "확인된 휴장일",
    current_bar_state: "not_expected", current_bar_ts: null };
  globalThis.fetch = async () => new Response(JSON.stringify(response));
  const closed = await krDeskLiveAdapter.fetchIntraday!({ code: "005930", session: "J", timeframe: "D" });
  assert.deepEqual(closed.overlay.intraday?.points, []);
  assert.deepEqual(closed.overlay.intraday?.today, { startTs: null, endTs: null, asOf: response.as_of, tradingDate: response.trading_date, coverage: "unavailable", status: "closed_day" });
  assert.equal(closed.partialNote, "확인된 휴장일");
  globalThis.fetch = async () => new Response(JSON.stringify({ ...response, window_status: "calendar_unavailable", empty_reason: "달력 미확인" }));
  const unknown = await krDeskLiveAdapter.fetchIntraday!({ code: "005930", session: "J", timeframe: "D" });
  assert.equal(unknown.overlay.intraday?.today?.status, "calendar_unavailable");
  assert.match(unknown.partialNote!, /달력 미확인.*거래일·거래 창 확인 불가/);
});

test("calendar before-open empty response keeps numeric bounds and still requires server date", async t => {
  const original = globalThis.fetch;
  t.after(() => { globalThis.fetch = original; });
  const start = Date.parse("2026-11-02T09:00:00+09:00") / 1000;
  const response = { source: "wts-calendar", venue: "krx", period: "3m", error: "", candles: [],
    as_of: "2026-11-01T23:59:59Z", state_as_of: "2026-11-01T23:59:59Z", trading_date: "2026-11-02",
    window: { start_ts: start, end_ts: start + 23400 },
    execution_windows: [{ venue: "krx", window_ref: "regular", start_ts: start, end_ts: start + 22800, emission: "Continuous" }],
    window_status: "before_open", coverage_status: "unavailable", empty_kind: "window", empty_reason: "선택 거래 창 시작 전",
    current_bar_state: "not_expected", current_bar_ts: null };
  globalThis.fetch = async () => new Response(JSON.stringify(response));
  const result = await krDeskLiveAdapter.fetchIntraday!({ code: "005930", session: "J", timeframe: "D" });
  assert.deepEqual(result.overlay.intraday?.points, []);
  assert.deepEqual(result.overlay.intraday?.today, { startTs: start, endTs: start + 23400,
    asOf: response.as_of, tradingDate: response.trading_date, coverage: "unavailable", status: "before_open" });
  assert.equal(result.partialNote, "선택 거래 창 시작 전");
  globalThis.fetch = async () => new Response(JSON.stringify({ ...response, trading_date: undefined }));
  await assert.rejects(krDeskLiveAdapter.fetchIntraday!({ code: "005930", session: "J", timeframe: "D" }), /거래일·기준시각 확인 불가/);
});

test("today backfill stays pending before date/row parsing; provider failures stay failures", async t => {
  const original = globalThis.fetch;
  t.after(() => { globalThis.fetch = original; });
  const { HistoryBackfillPending } = await import("./history-backfill");
  globalThis.fetch = async () => Response.json({ empty_kind: "history_backfill", backfill_bars: 0, candles: [] }, { status: 202 });
  await assert.rejects(krDeskLiveAdapter.fetchIntraday!({ code: "086280", session: "UN", timeframe: "3m" }), HistoryBackfillPending);
  globalThis.fetch = async () => Response.json({ message: "조회 실패", empty_kind: "query_failed", candles: [] }, { status: 502 });
  await assert.rejects(krDeskLiveAdapter.fetchIntraday!({ code: "086280", session: "UN", timeframe: "3m" }), error => !(error instanceof HistoryBackfillPending));
});
