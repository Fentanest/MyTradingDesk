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

// Answers below are [bar time, display, send number of the request that produced it].
// G4UI-FLICKER (reviewer's isolated repro, virtual clock 61s x2): the server answers
// "미확보(불러오는 중)" for today while it re-acquires; the shown close, badge and query basis
// must not move across the three requests.
test("a background re-query in progress never takes back a shown after-hours value", async () => {
  const { NO_KR_AFTER_KEPT, keepKrDailyDisplay, krAfterViewStatus, mergeKrDailyDisplay } = await import("./kr-daily-display");
  const today = Date.parse("2026-11-13T00:00:00Z") / 1000, past = today - 86400;
  const rows: DeskCandle[] = [past, today].map(time => ({ ...official, time, high: 110, low: 90, close: 100, dailyDisplay: undefined }));
  const value = (asOf: string) => ({ after_high: 155, after_low: 85, after_close: 150, reason: "", query_as_of: asOf, quoted_at: null });
  const loading = { after_high: null, after_low: null, after_close: null, reason: "미확보(불러오는 중)", query_as_of: null, quoted_at: null };
  let kept = NO_KR_AFTER_KEPT;
  const timeline: { close: number; warning: string | null; basis: string | null }[] = [];
  for (const [seq, todayAnswer] of [[1, value("2026-11-13T08:00:00Z")], [2, loading], [3, value("2026-11-13T08:00:00Z")]] as const) {
    kept = keepKrDailyDisplay(kept, [[past, value("2026-11-12T11:30:00Z"), seq], [today, todayAnswer, seq]]);
    const shown = mergeKrDailyDisplay(rows, kept.byTime);
    const status = krAfterViewStatus(shown, kept.refreshFailed);
    timeline.push({ close: krDailyDisplay(shown, "after")[1].close, warning: status.warning, basis: status.basis });
  }
  assert.equal(timeline[0].close, 150);
  assert.equal(timeline[0].warning, null);
  assert.match(timeline[0].basis ?? "", /11\. 13\. 17:00/);
  for (const step of timeline) assert.deepEqual(step, timeline[0], JSON.stringify(timeline));
});

// G4UI-R2-FAIL-NOTICE: a failed request keeps the shown value and the fixed failure wording
// until a finished answer from a later request; in-progress answers in between change neither.
test("a failed re-query stays announced until a finished answer, not until any answer", async () => {
  const { KR_RANGE_FAILED, NO_KR_AFTER_KEPT, keepKrDailyDisplay, krAfterViewStatus, mergeKrDailyDisplay } = await import("./kr-daily-display");
  const time = Date.parse("2026-11-13T00:00:00Z") / 1000;
  const row: DeskCandle = { ...official, time, high: 110, low: 90, close: 100, dailyDisplay: undefined };
  const value = (close: number, asOf: string) => ({ after_high: close + 5, after_low: 85, after_close: close, reason: "", query_as_of: asOf, quoted_at: null });
  const loading = { after_high: null, after_low: null, after_close: null, reason: "미확보(불러오는 중)", query_as_of: null, quoted_at: null };
  let kept = keepKrDailyDisplay(NO_KR_AFTER_KEPT, [[time, value(180, "2026-11-13T08:04:00Z"), 1]]);
  const seen: string[] = [];
  for (const [seq, answer] of [[2, KR_RANGE_FAILED], [3, loading], [4, KR_RANGE_FAILED], [5, KR_RANGE_FAILED], [6, value(190, "2026-11-13T08:05:00Z")]] as const) {
    kept = keepKrDailyDisplay(kept, [[time, answer, seq]]);
    const shown = mergeKrDailyDisplay([row], kept.byTime);
    seen.push(`${krDailyDisplay(shown, "after")[0].close}|${krAfterViewStatus(shown, kept.refreshFailed).warning}`);
  }
  const failedText = "180|장후 재조회 실패 · 마지막 확인 값 표시";
  assert.deepEqual(seen, [failedText, failedText, failedText, failedText, "190|null"]);
});

// G4UI-R4-INITIAL-FAILURE-LIFETIME (Astra): a date still acquiring its first value keeps the
// failure through in-progress and "장후 거래 아직 없음" answers until a finished answer.
test("a failure of a date without a value lasts until a finished answer", async () => {
  const { KR_RANGE_FAILED, NO_KR_AFTER_KEPT, keepKrDailyDisplay, krAfterViewStatus, mergeKrDailyDisplay } = await import("./kr-daily-display");
  const time = Date.parse("2026-11-13T00:00:00Z") / 1000;
  const row: DeskCandle = { ...official, time, high: 110, low: 90, close: 100, dailyDisplay: undefined };
  const loading = { after_high: null, after_low: null, after_close: null, reason: "미확보(불러오는 중)", query_as_of: null };
  const soFar = { after_high: null, after_low: null, after_close: null, reason: "장후 거래 아직 없음", query_as_of: "2026-11-13T08:02:00Z" };
  const complete = { after_high: 155, after_low: 85, after_close: 150, reason: "", query_as_of: "2026-11-13T08:03:00Z" };
  let kept = NO_KR_AFTER_KEPT;
  const badges: (string | null)[] = [];
  for (const [seq, answer] of [[1, loading], [2, KR_RANGE_FAILED], [3, loading], [4, soFar], [5, complete]] as const) {
    kept = keepKrDailyDisplay(kept, [[time, answer, seq]]);
    badges.push(krAfterViewStatus(mergeKrDailyDisplay([row], kept.byTime), kept.refreshFailed).warning);
  }
  assert.equal(badges[2], badges[1]);
  assert.match(badges[1] ?? "", /장후 재조회 실패/);
  assert.match(badges[3] ?? "", /장후 재조회 실패/);
  assert.equal(badges[4], null);
});

// G4UI-R4-SERVER-CLOCK-REENTRY (Astra): the server recomputes "beyond range" from its wall
// clock on every request; after a clock step back a later request answers 180 again, and the
// later request's answer is shown. The same date's 180 delivered by an earlier request that
// arrives late, or a cached row folded again, changes nothing.
test("the latest-sent request's finished answer decides, beyond range included", async () => {
  const { NO_KR_AFTER_KEPT, keepKrDailyDisplay, krRowDisplays } = await import("./kr-daily-display");
  const time = Date.parse("2025-11-13T00:00:00Z") / 1000;
  const value = { after_high: 185, after_low: 85, after_close: 180, reason: "", query_as_of: "2025-11-13T11:30:00Z" };
  const outside = { after_high: null, after_low: null, after_close: null, reason: "공급자 제공 범위 밖(분봉 보관 1년)", query_as_of: null };
  const closes: (number | string)[] = [];
  let kept = NO_KR_AFTER_KEPT;
  for (const [seq, answer] of [[1, value], [2, outside], [3, value], [4, value]] as const) {
    kept = keepKrDailyDisplay(kept, [[time, answer, seq]]);
    closes.push(kept.byTime.get(time)?.after_close ?? kept.byTime.get(time)?.reason ?? "-");
  }
  assert.deepEqual(closes, [180, outside.reason, 180, 180]);
  // A cached row from request 1 folded again after request 2 said "beyond range": no change.
  const cached: DeskCandle = { ...official, time, dailyDisplay: value, dailyDisplaySeq: 1 };
  const excluded = keepKrDailyDisplay(keepKrDailyDisplay(NO_KR_AFTER_KEPT, krRowDisplays([cached])), [[time, outside, 2]]);
  assert.equal(keepKrDailyDisplay(excluded, krRowDisplays([cached])), excluded);
});

// Every combination under one definition: an answer's place is the send number of its request.
test("after-hours display order: send order x arrival order x answer kinds x re-folds x contexts", async () => {
  const { KR_RANGE_FAILED, NO_KR_AFTER_KEPT, keepKrDailyDisplay } = await import("./kr-daily-display");
  const D = Date.parse("2025-11-13T00:00:00Z") / 1000, T = Date.parse("2026-11-13T00:00:00Z") / 1000;
  const V = (c: number, asOf = "2026-11-13T08:00:00Z") => ({ after_high: c + 5, after_low: 85, after_close: c, reason: "", query_as_of: asOf, quoted_at: null });
  const N = { after_high: null, after_low: null, after_close: null, reason: "장후 거래 없음", query_as_of: "2026-11-13T11:30:00Z", quoted_at: null };
  const S = { after_high: null, after_low: null, after_close: null, reason: "장후 거래 아직 없음", query_as_of: "2026-11-13T08:00:00Z", quoted_at: null };
  const O = { after_high: null, after_low: null, after_close: null, reason: "공급자 제공 범위 밖(분봉 보관 1년)", query_as_of: null, quoted_at: null };
  const L = { after_high: null, after_low: null, after_close: null, reason: "미확보(불러오는 중)", query_as_of: null, quoted_at: null };
  const F = KR_RANGE_FAILED;
  const DF = { after_high: null, after_low: null, after_close: null, reason: "미확보(시세 캐시 미확보: query_failed (history_consumer_expired))", query_as_of: null, quoted_at: null };
  const show = (d: KrDailyDisplay | undefined) => d ? (d.after_close != null ? String(d.after_close) : d.reason) : "-";
  // name, date, [send number, answer] in ARRIVAL order, expected shown, expected failure mark
  const cases: [string, number, [number, KrDailyDisplay][], string, boolean][] = [
    ["beyond range alone", D, [[1, O]], O.reason, false],
    ["R3: old value from an earlier request arrives after beyond range", D, [[2, O], [1, V(140, "2025-11-13T11:30:00Z")]], O.reason, false],
    ["value, then beyond range from a later request", D, [[1, V(150, "2025-11-13T11:30:00Z")], [2, O]], O.reason, false],
    ["Astra clock step back: value, beyond range, value again from later requests", D, [[1, V(180, "2025-11-13T11:30:00Z")], [2, O], [3, V(180, "2025-11-13T11:30:00Z")]], "180", false],
    ["Sol r2: 170, beyond range, 180 from a later request", T, [[1, V(170, "2026-11-13T08:03:00Z")], [2, O], [3, V(180, "2026-11-13T08:04:00Z")]], "180", false],
    ["170, beyond range (req 3), 140 from earlier req 2 arriving late", T, [[1, V(170, "2026-11-13T08:03:00Z")], [3, O], [2, V(140, "2026-11-13T07:59:00Z")]], O.reason, false],
    ["later request with an older query time decides (query time is display only)", T, [[1, V(150, "2026-11-13T08:00:00Z")], [2, V(160, "2026-11-13T08:01:00Z")], [3, V(140, "2026-11-13T07:59:00Z")]], "140", false],
    ["earlier request arriving late changes nothing", T, [[1, V(150)], [3, V(160)], [2, V(140)]], "160", false],
    ["same request folded twice", T, [[1, V(150)], [1, V(151)]], "150", false],
    ["no-trade, then value from a later request", T, [[1, N], [2, V(170)]], "170", false],
    ["value, then no-trade from a later request", T, [[1, V(170)], [2, N]], N.reason, false],
    ["in-progress alone", T, [[1, L]], L.reason, false],
    ["in-progress after value", T, [[1, V(150)], [2, L]], "150", false],
    ["in-progress after beyond range", D, [[1, O], [2, L]], O.reason, false],
    ["value, failure", T, [[1, V(150)], [2, F]], "150", true],
    ["no-trade, failure (same fixed wording, whatever the kept answer)", T, [[1, N], [2, F]], N.reason, true],
    ["new date finishes once: in-progress x2, value, in-progress x2", T, [[1, L], [2, L], [3, V(150)], [4, L], [5, L]], "150", false],
    ["value, failure, in-progress", T, [[1, V(150)], [2, F], [3, L]], "150", true],
    ["value, failure, later finished clears", T, [[1, V(150)], [2, F], [3, V(160)]], "160", false],
    ["value, failure (req 3), finished from earlier req 2 arriving late: shown but still failed", T, [[1, V(150)], [3, F], [2, V(140)]], "140", true],
    ["failure from a request older than the shown value arriving late", T, [[2, V(150)], [1, F]], "150", false],
    ["server failure answer marks like an HTTP failure", T, [[1, V(150)], [2, DF]], "150", true],
    ["failure folded again from its cached row: no change, later finished clears", T, [[1, V(150)], [2, DF], [2, DF], [3, V(160)]], "160", false],
    ["Astra initial: in-progress, failure, in-progress, so-far", T, [[1, L], [2, F], [3, L], [4, S]], F.reason, true],
    ["Astra initial: ... then finished", T, [[1, L], [2, F], [3, L], [4, S], [5, V(150)]], "150", false],
    ["failure first, then beyond range clears", D, [[1, F], [2, O]], O.reason, false],
    ["beyond range, failure", D, [[1, O], [2, F]], O.reason, true],
    ["failure (req 2), beyond range from earlier req 1 late: shown, still failed", D, [[2, F], [1, O]], O.reason, true],
    ["so-far alone", T, [[1, S]], S.reason, false],
    ["so-far, then value", T, [[1, S], [2, V(150)]], "150", false],
    ["value, then so-far", T, [[1, V(150)], [2, S]], "150", false],
    ["beyond range, then so-far", D, [[1, O], [2, S]], O.reason, false],
    ["in-progress, then so-far", T, [[1, L], [2, S]], S.reason, false],
    ["so-far, then in-progress", T, [[1, S], [2, L]], S.reason, false],
  ];
  for (const [name, time, answers, shown, marked] of cases) {
    let k = NO_KR_AFTER_KEPT;
    for (const [seq, answer] of answers) k = keepKrDailyDisplay(k, [[time, answer, seq]]);
    assert.equal(show(k.byTime.get(time)), shown, name);
    assert.equal(k.refreshFailed.has(time), marked, name);
  }
  assert.equal(NO_KR_AFTER_KEPT.byTime.size + NO_KR_AFTER_KEPT.formalSeq.size + NO_KR_AFTER_KEPT.shownSeq.size + NO_KR_AFTER_KEPT.refreshFailed.size, 0, "shared empty state untouched");
  // Dates are independent; a symbol/axis/date context switch starts from the empty state.
  let two = keepKrDailyDisplay(NO_KR_AFTER_KEPT, [[T, V(195), 1], [D, O, 1]]);
  two = keepKrDailyDisplay(two, [[T, F, 2], [D, V(140, "2025-11-13T11:30:00Z"), 0]]);
  assert.deepEqual([show(two.byTime.get(T)), two.refreshFailed.has(T), show(two.byTime.get(D)), two.refreshFailed.has(D)], ["195", true, O.reason, false]);
});

// One counter for both paths: the shared daily poll request is numbered when it is sent, and a
// range request sent after it gets a larger number (so its answer is the newer one).
test("poll and range requests take their send numbers from one counter", async (t) => {
  const { sharedKrDailyRequest } = await import("./kr-daily-request");
  const { nextKrDisplaySeq } = await import("./kr-daily-display");
  const original = globalThis.fetch;
  t.after(() => { globalThis.fetch = original; });
  globalThis.fetch = (async () => Response.json({ venue: "krx", period: "D", candles: [] })) as typeof fetch;
  const first = await sharedKrDailyRequest("005930", "J", "D");
  const range = nextKrDisplaySeq();
  const second = await sharedKrDailyRequest("005930", "J", "D");
  assert.ok(first.displaySeq < range && range < second.displaySeq, JSON.stringify({ first: first.displaySeq, range, second: second.displaySeq }));
});
