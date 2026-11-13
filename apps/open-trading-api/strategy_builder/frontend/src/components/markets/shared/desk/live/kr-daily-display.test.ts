import assert from "node:assert/strict";
import test from "node:test";
import { krDailyDisplay, type KrDailyDisplay } from "./kr-daily-display";
import { deskFormingRender } from "./forming-render";
import type { DeskCandle } from "../types";

const official: DeskCandle = {time:1790899200,open:70000,high:71000,low:69000,close:70500,volume:11501250,
  dailyDisplay:{after_high:72000,after_low:68000,after_close:71500,reason:""}};

// KRX D (2026-10-22): price = regular session, volume = whole trading day.
test("U9 toggle preserves official input and never adds after volume twice", () => {
  const regular=krDailyDisplay([official],"regular")[0];
  const after=krDailyDisplay([official],"after")[0];
  assert.deepEqual(regular,official);
  assert.equal(after.volume,11501250);assert.equal(after.high,72000);assert.equal(after.low,68000);assert.equal(after.close,71500);
  assert.equal(official.close,70500);assert.equal(official.volume,11501250);
  const period={...official,dailyDisplay:undefined};
  assert.deepEqual(krDailyDisplay([period],"after"),[period]);
});
test("regular view keeps the official whole-day volume when after minutes are missing", () => {
  const missing={...official,dailyDisplay:{after_high:null,after_low:null,after_close:null,reason:"provider_query_failed"}};
  const rows=krDailyDisplay([missing],"regular");
  const render=deskFormingRender({rows,timeframe:"D",theme:"light",market:"kr",forming:null});
  assert.equal(render.candles.length,1);assert.equal(render.volumes[0].value,11501250);
});

// R2-G4UI: in the after view a shown row without an after-hours value draws its regular
// candle. That must be announced (counted by reason), not hidden behind newer rows that
// have values; a confirmed no-trade day is not missing.
test("after-view status counts shown rows still drawn with the regular candle", async () => {
  const { krAfterViewStatus } = await import("./kr-daily-display");
  const past: DeskCandle = { ...official, time: official.time - 86400, close: 100, dailyDisplay: undefined };
  const recent: DeskCandle = { ...official, dailyDisplay: { after_high: 150, after_low: 90, after_close: 150, reason: "", query_as_of: "2026-10-02T11:30:00Z" } };
  const quiet: DeskCandle = { ...official, time: official.time + 86400, dailyDisplay: { after_high: null, after_low: null, after_close: null, reason: "장후 거래 없음" } };
  const old: DeskCandle = { ...official, time: official.time - 400 * 86400, dailyDisplay: { after_high: null, after_low: null, after_close: null, reason: "공급자 제공 범위 밖(분봉 보관 1년)" } };
  const status = krAfterViewStatus([old, past, recent, quiet]);
  assert.equal(status.warning, "장후 미반영 2일 · 정규장 값 표시 (불러오는 중 1 · 제공 범위 밖 1)");
  assert.match(status.basis ?? "", /^장후 조회 기준 /);
  assert.equal(krAfterViewStatus([recent, quiet]).warning, null);
  assert.equal(krAfterViewStatus([recent], new Set([recent.time])).warning, "장후 재조회 실패 · 마지막 확인 값 표시");
});

test("visible span follows the chart's logical range over the rows", async () => {
  const { krVisibleDateSpan } = await import("./kr-daily-display");
  const rows = [0, 1, 2, 3].map(i => ({ ...official, time: official.time + i * 86400 }));
  assert.deepEqual(krVisibleDateSpan(rows, { from: 1.4, to: 2.2 }), { from: "20261003", to: "20261005" });
  assert.deepEqual(krVisibleDateSpan(rows, { from: -5, to: 99 }), { from: "20261002", to: "20261005" });
  assert.equal(krVisibleDateSpan(rows, null), null);
});

test("the visible span is asked with its own dates and the answer replaces the row display", async (t) => {
  const { getKrDailyDisplayRange } = await import("@/lib/api/market");
  const { mergeKrDailyDisplay } = await import("./kr-daily-display");
  const original = globalThis.fetch;
  t.after(() => { globalThis.fetch = original; });
  let asked: URL | null = null;
  globalThis.fetch = (async (input: RequestInfo | URL) => {
    asked = new URL(String(input));
    return Response.json({ venue: "krx", period: "D", candles: [{ ts: official.time, date: "20261002", o: 1, h: 1, l: 1, c: 1, v: 1, unsettled: false,
      daily_display: { after_high: 72500, after_low: 68000, after_close: 72000, reason: "", query_as_of: "2026-10-02T11:30:00Z", quoted_at: null } }] });
  }) as typeof fetch;
  const fetched = await getKrDailyDisplayRange("005930", "20250514", "20251110");
  const url = asked as URL | null;
  assert.equal(url?.pathname, "/api/markets/realtime/daily-candles/005930");
  assert.deepEqual(Object.fromEntries(url!.searchParams), { market: "J", period: "D", from: "20250514", to: "20251110", daily_display_from: "20250514" });
  const merged = mergeKrDailyDisplay([official], fetched);
  assert.equal(merged[0].dailyDisplay?.after_close, 72000);
  assert.equal(krDailyDisplay(merged, "after")[0].close, 72000);
});

// G4UI-FLICKER (reviewer's isolated repro, virtual clock 61s x2): the server answers
// "미확보(불러오는 중)" for today while it re-acquires (its live value lives 20s after
// delivery, the view asks every 60s). Each answer is folded the way the panel folds the
// 60s range responses; the shown close, badge and query basis must not move.
test("a background re-query in progress never takes back a shown after-hours value", async () => {
  const { NO_KR_AFTER_KEPT, keepKrDailyDisplay, krAfterViewStatus, mergeKrDailyDisplay } = await import("./kr-daily-display");
  const today = Date.parse("2026-11-13T00:00:00Z") / 1000, past = today - 86400;
  const rows: DeskCandle[] = [past, today].map(time => ({ ...official, time, high: 110, low: 90, close: 100, dailyDisplay: undefined }));
  const value = (asOf: string) => ({ after_high: 155, after_low: 85, after_close: 150, reason: "", query_as_of: asOf, quoted_at: null });
  const loading = { after_high: null, after_low: null, after_close: null, reason: "미확보(불러오는 중)", query_as_of: null, quoted_at: null };
  const pastValue = value("2026-11-12T11:30:00Z");
  let kept = NO_KR_AFTER_KEPT;
  const timeline: { at: string; close: number; warning: string | null; basis: string | null }[] = [];
  for (const [at, todayAnswer] of [["17:00:09", value("2026-11-13T08:00:00Z")], ["17:01:11", loading], ["17:02:14", value("2026-11-13T08:00:00Z")]] as const) {
    kept = keepKrDailyDisplay(kept, new Map([[past, pastValue], [today, todayAnswer]]));
    const shown = mergeKrDailyDisplay(rows, kept.byTime);
    const status = krAfterViewStatus(shown, kept.refreshFailed);
    timeline.push({ at, close: krDailyDisplay(shown, "after")[1].close, warning: status.warning, basis: status.basis });
  }
  const first = timeline[0];
  assert.equal(first.close, 150);
  assert.equal(first.warning, null);
  assert.match(first.basis ?? "", /11\. 13\. 17:00/);
  for (const step of timeline) assert.deepEqual({ ...step, at: first.at }, first, JSON.stringify(timeline));
});

// A failed re-query of a date that shows an answer keeps the answer and says so with one
// fixed wording, whatever kind of answer is kept; a date that never had a value goes from
// "불러오는 중" to finished exactly once.
test("a failed re-query keeps the shown answer; a new date finishes once", async () => {
  const { NO_KR_AFTER_KEPT, keepKrDailyDisplay, krAfterViewStatus, mergeKrDailyDisplay } = await import("./kr-daily-display");
  const empty = NO_KR_AFTER_KEPT;
  const failure = { after_high: null, after_low: null, after_close: null, reason: "미확보(시세 캐시 미확보: query_failed (history_consumer_expired))", query_as_of: "2026-10-02T11:30:00Z" };
  for (const answer of [official.dailyDisplay!, { after_high: null, after_low: null, after_close: null, reason: "장후 거래 없음", query_as_of: "2026-10-02T11:30:00Z" }]) {
    const kept = keepKrDailyDisplay(keepKrDailyDisplay(empty, [[official.time, answer]]), [[official.time, failure]]);
    assert.equal(kept.byTime.get(official.time), answer);
    assert.equal(krAfterViewStatus(mergeKrDailyDisplay([official], kept.byTime), kept.refreshFailed).warning, "장후 재조회 실패 · 마지막 확인 값 표시");
  }
  const loading = { after_high: null, after_low: null, after_close: null, reason: "미확보(불러오는 중)" };
  let kept = empty;
  const seen: (string | null)[] = [];
  for (const d of [loading, loading, official.dailyDisplay!, loading, loading]) {
    kept = keepKrDailyDisplay(kept, [[official.time, d]]);
    seen.push(krAfterViewStatus(mergeKrDailyDisplay([official], kept.byTime), kept.refreshFailed).warning);
  }
  const loadingWarning = "장후 미반영 1일 · 정규장 값 표시 (불러오는 중 1)";
  assert.deepEqual(seen, [loadingWarning, loadingWarning, null, null, null]);
});

// G4UI-R2-FAIL-NOTICE (reviewer's browser sequence): a failed range request keeps the shown
// value and the fixed failure wording until a finished answer for that date; an in-progress
// answer in between changes neither.
test("a failed re-query stays announced until a finished answer, not until any answer", async () => {
  const { KR_RANGE_FAILED, NO_KR_AFTER_KEPT, keepKrDailyDisplay, krAfterViewStatus, mergeKrDailyDisplay } = await import("./kr-daily-display");
  const time = Date.parse("2026-11-13T00:00:00Z") / 1000;
  const row: DeskCandle = { ...official, time, high: 110, low: 90, close: 100, dailyDisplay: undefined };
  const value = (close: number, asOf: string) => ({ after_high: close + 5, after_low: 85, after_close: close, reason: "", query_as_of: asOf, quoted_at: null });
  const loading = { after_high: null, after_low: null, after_close: null, reason: "미확보(불러오는 중)", query_as_of: null, quoted_at: null };
  let kept = keepKrDailyDisplay(NO_KR_AFTER_KEPT, [[time, value(180, "2026-11-13T08:04:00Z")]]);
  const seen: string[] = [];
  for (const answer of [KR_RANGE_FAILED, loading, KR_RANGE_FAILED, KR_RANGE_FAILED, value(190, "2026-11-13T08:05:00Z")]) {
    kept = keepKrDailyDisplay(kept, [[time, answer]]);
    const shown = mergeKrDailyDisplay([row], kept.byTime);
    seen.push(`${krDailyDisplay(shown, "after")[0].close}|${krAfterViewStatus(shown, kept.refreshFailed).warning}`);
  }
  const failedText = "180|장후 재조회 실패 · 마지막 확인 값 표시";
  assert.deepEqual(seen, [failedText, failedText, failedText, failedText, "190|null"]);
});

// G4UI-R2-OLD-OUTSIDE (reviewer's independent counterexamples, kept verbatim in substance).
test("a newer dated completion replaces the value and an older dated completion cannot undo it", async () => {
  const { NO_KR_AFTER_KEPT, keepKrDailyDisplay } = await import("./kr-daily-display");
  const value = (c: number, asof: string) => ({ after_high: c + 5, after_low: 85, after_close: c, reason: "", query_as_of: asof });
  const time = Date.parse("2026-11-13T00:00:00Z") / 1000;
  let k = keepKrDailyDisplay(NO_KR_AFTER_KEPT, [[time, value(150, "2026-11-13T08:00:00Z")]]);
  k = keepKrDailyDisplay(k, [[time, value(160, "2026-11-13T08:01:00Z")]]); assert.equal(k.byTime.get(time)?.after_close, 160);
  k = keepKrDailyDisplay(k, [[time, value(140, "2026-11-13T07:59:00Z")]]); assert.equal(k.byTime.get(time)?.after_close, 160);
});

test("a cached history display cannot undo the later confirmed provider-range exclusion", async () => {
  const { NO_KR_AFTER_KEPT, keepKrDailyDisplay, krAfterViewStatus, krNewRowDisplays, krRowDisplays, mergeKrDailyDisplay } = await import("./kr-daily-display");
  const value = (c: number, asof: string) => ({ after_high: c + 5, after_low: 85, after_close: c, reason: "", query_as_of: asof });
  const outside = { after_high: null, after_low: null, after_close: null, reason: "공급자 제공 범위 밖(분봉 보관 1년)", query_as_of: null };
  const time = Date.parse("2025-11-13T00:00:00Z") / 1000;
  const row: DeskCandle = { time, open: 100, high: 110, low: 90, close: 100, volume: 100, dailyDisplay: value(150, "2025-11-13T11:30:00Z") };
  let k = keepKrDailyDisplay(NO_KR_AFTER_KEPT, krRowDisplays([row]));
  k = keepKrDailyDisplay(k, [[time, outside]]);
  const check = (kept: typeof k) => {
    const shown = mergeKrDailyDisplay([row], kept.byTime);
    assert.equal(krDailyDisplay(shown, "after")[0].close, 100);
    assert.match(krAfterViewStatus(shown, kept.refreshFailed).warning ?? "", /제공 범위 밖 1/);
  };
  check(k);
  // The panel folds only displays received since the last rows: the same cached row is none.
  const pollRow: DeskCandle = { ...official, time: time + 400 * 86400 };
  assert.deepEqual(krNewRowDisplays([row], [row, pollRow]), [[pollRow.time, pollRow.dailyDisplay]]);
  // Even folded again directly, its 2025 confirmation is before the exclusion was received.
  check(keepKrDailyDisplay(k, krRowDisplays([row])));
});

// G4UI-R3: one ordering definition, every combination. A newly received finished answer
// replaces the kept one unless its server-time stamp is earlier (equal: later receipt wins);
// stamp = query_as_of, or just after the date's 20:30 KST cutoff for an answer without one
// ("beyond range" is only given a year after the date). In-progress answers change nothing;
// failures mark a kept answer; a cached row folded again is not a receipt (krNewRowDisplays).
test("after-hours display order: every combination of untimed/dated/in-progress/failure answers", async () => {
  const { KR_RANGE_FAILED, NO_KR_AFTER_KEPT, keepKrDailyDisplay } = await import("./kr-daily-display");
  const D = Date.parse("2025-11-13T00:00:00Z") / 1000, T = Date.parse("2026-11-13T00:00:00Z") / 1000;
  const V = (c: number, asOf: string) => ({ after_high: c + 5, after_low: 85, after_close: c, reason: "", query_as_of: asOf, quoted_at: null });
  const N = (asOf: string) => ({ after_high: null, after_low: null, after_close: null, reason: "장후 거래 없음", query_as_of: asOf, quoted_at: null });
  const S = (asOf: string) => ({ after_high: null, after_low: null, after_close: null, reason: "장후 거래 아직 없음", query_as_of: asOf, quoted_at: null });
  const O = { after_high: null, after_low: null, after_close: null, reason: "공급자 제공 범위 밖(분봉 보관 1년)", query_as_of: null, quoted_at: null };
  const L = { after_high: null, after_low: null, after_close: null, reason: "미확보(불러오는 중)", query_as_of: null, quoted_at: null };
  const F = KR_RANGE_FAILED;
  const DC = "2025-11-13T11:30:00Z"; // D's 20:30 KST cutoff: the query time of D's finished answers
  type Answer = KrDailyDisplay;
  const show = (d: Answer | undefined) => d ? (d.after_close != null ? String(d.after_close) : d.reason) : "-";
  const cases: [string, number, Answer[], string, boolean][] = [
    // name, date, answers in receipt order, expected shown, expected re-query failure mark
    ["untimed first", D, [O], O.reason, false],
    ["untimed first, then late old dated (reviewer R3)", D, [O, V(140, DC)], O.reason, false],
    ["dated first, then untimed", D, [V(150, DC), O], O.reason, false],
    ["dated, untimed, the same old dated delivered again (new object)", D, [V(150, DC), O, V(150, DC)], O.reason, false],
    ["untimed twice", D, [O, O], O.reason, false],
    ["today: dated 17:03, untimed, late older 16:59", T, [V(170, "2026-11-13T08:03:00Z"), O, V(140, "2026-11-13T07:59:00Z")], O.reason, false],
    // Conflict cell (총괄 판정 필요): the r2 fixture expects 180 here, but the server never says
    // "beyond range" for today, and every dated answer for today is at or before today's cutoff.
    ["today: dated 17:03, untimed, dated 17:04", T, [V(170, "2026-11-13T08:03:00Z"), O, V(180, "2026-11-13T08:04:00Z")], O.reason, false],
    ["dated newer replaces, older ignored", T, [V(150, "2026-11-13T08:00:00Z"), V(160, "2026-11-13T08:01:00Z"), V(140, "2026-11-13T07:59:00Z")], "160", false],
    ["same stamp delivered again: later receipt wins", D, [V(150, DC), V(151, DC)], "151", false],
    ["no-trade older than value is ignored", T, [V(170, "2026-11-13T08:03:00Z"), N("2026-11-13T08:02:00Z")], "170", false],
    ["value after no-trade replaces it", T, [N("2026-11-13T08:02:00Z"), V(170, "2026-11-13T08:03:00Z")], "170", false],
    ["in-progress alone", T, [L], L.reason, false],
    ["in-progress after value", T, [V(150, "2026-11-13T08:00:00Z"), L], "150", false],
    ["in-progress after untimed", D, [O, L], O.reason, false],
    ["in-progress after failure", T, [F, L], F.reason, false],
    ["failure after value keeps value, marks", T, [V(150, "2026-11-13T08:00:00Z"), F], "150", true],
    ["failure, in-progress: mark stays", T, [V(150, "2026-11-13T08:00:00Z"), F, L], "150", true],
    ["failure, newer finished clears", T, [V(150, "2026-11-13T08:00:00Z"), F, V(160, "2026-11-13T08:01:00Z")], "160", false],
    ["failure, older finished (late) neither replaces nor clears", T, [V(150, "2026-11-13T08:00:00Z"), F, V(140, "2026-11-13T07:59:00Z")], "150", true],
    ["failure after untimed keeps it, marks", D, [O, F], O.reason, true],
    ["untimed after failure replaces and clears", D, [F, O], O.reason, false],
    ["so-far alone", T, [S("2026-11-13T08:00:00Z")], "장후 거래 아직 없음", false],
    ["so-far, then value", T, [S("2026-11-13T08:00:00Z"), V(150, "2026-11-13T08:05:00Z")], "150", false],
    ["value, then so-far", T, [V(150, "2026-11-13T08:05:00Z"), S("2026-11-13T08:06:00Z")], "150", false],
    ["untimed, then so-far", D, [O, S(DC)], O.reason, false],
  ];
  for (const [name, time, answers, shown, marked] of cases) {
    let k = NO_KR_AFTER_KEPT;
    for (const answer of answers) k = keepKrDailyDisplay(k, [[time, answer]]);
    assert.equal(show(k.byTime.get(time)), shown, name);
    assert.equal(k.refreshFailed.has(time), marked, name);
  }
  assert.equal(NO_KR_AFTER_KEPT.byTime.size + NO_KR_AFTER_KEPT.stamps.size + NO_KR_AFTER_KEPT.refreshFailed.size, 0, "shared empty state untouched");
  // Dates are independent; another symbol/date context starts from the empty state.
  let two = keepKrDailyDisplay(NO_KR_AFTER_KEPT, [[T, V(195, "2026-11-13T08:06:00Z")], [D, O]]);
  two = keepKrDailyDisplay(two, [[T, F], [D, V(140, DC)]]);
  assert.deepEqual([show(two.byTime.get(T)), two.refreshFailed.has(T), show(two.byTime.get(D)), two.refreshFailed.has(D)], ["195", true, O.reason, false]);
});
