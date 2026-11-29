import "@/test-support/network-isolation";
import assert from "node:assert/strict";
import test from "node:test";
import { KR_RANGE_FAILED, KR_VERSION_MISMATCH, NO_KR_AFTER_KEPT, keepKrDailyDisplay, krAfterViewStatus, krDailyDisplay, krResponseBoot, mergeKrDailyDisplay, type KrAfterKept, type KrAnswer, type KrDailyDisplay } from "./kr-daily-display";
import { deskFormingRender } from "./forming-render";
import type { DeskCandle } from "../types";

// After-hours display ordering, screen side (DESIGN-G4UI-ORDERING v2.2 §4.2-4.3).
const A = "a".repeat(32), B = "b".repeat(32);
const T = Date.parse("2026-11-13T00:00:00Z") / 1000, D = Date.parse("2025-11-13T00:00:00Z") / 1000;
const official: DeskCandle = { time: 1790899200, open: 70000, high: 71000, low: 69000, close: 70500, volume: 11501250 };
const V = (close: number, ver: number, asOf = "2026-11-13T08:00:00Z"): KrDailyDisplay =>
  ({ after_high: close + 5, after_low: 85, after_close: close, reason: "", query_as_of: asOf, quoted_at: null, answer_version: ver, after_obs: { high: close + 5, low: 85, close, quoted_at: null } });
const N = (ver: number): KrDailyDisplay => ({ after_high: null, after_low: null, after_close: null, reason: "장후 거래 없음", query_as_of: "2026-11-13T11:30:00Z", answer_version: ver });
const O = (ver: number): KrDailyDisplay => ({ after_high: null, after_low: null, after_close: null, reason: "공급자 제공 범위 밖(분봉 보관 1년)", query_as_of: null, answer_version: ver });
const L: KrDailyDisplay = { after_high: null, after_low: null, after_close: null, reason: "미확보(불러오는 중)", query_as_of: null };
const S = (ver: number): KrDailyDisplay => ({ after_high: null, after_low: null, after_close: null, reason: "장후 거래 아직 없음", query_as_of: "2026-11-13T08:00:00Z", answer_version: ver });
const DF = (ver: number): KrDailyDisplay => ({ after_high: null, after_low: null, after_close: null, reason: "미확보(시세 캐시 미확보: query_failed (history_consumer_expired))", query_as_of: null, answer_version: ver });
const show = (d: KrDailyDisplay | undefined) => d ? (d.after_close != null ? String(d.after_close) : d.reason) : "-";
const fold = (answers: KrAnswer[], active: string | null, from: KrAfterKept = NO_KR_AFTER_KEPT) =>
  answers.reduce((k, answer) => keepKrDailyDisplay(k, [answer], active), from);

// D3 composition: the after view combines the CURRENT official row with the observation alone.
test("after view combines the current official row with the after-hours observation", () => {
  const row = { ...official, dailyDisplay: V(71500, 1) };
  assert.deepEqual(krDailyDisplay([row], "regular")[0], row);
  const after = krDailyDisplay([row], "after")[0];
  assert.deepEqual([after.high, after.low, after.close, after.volume], [71505, 85, 71500, 11501250]);
  // The official bar was corrected (high -> 72000): same observation, the corrected high shows.
  assert.equal(krDailyDisplay([{ ...row, high: 72000 }], "after")[0].high, 72000);
  // No traded after-hours bar (no-trade / beyond range / not yet): the official candle, never 0.
  assert.deepEqual(krDailyDisplay([{ ...official, dailyDisplay: N(2) }], "after")[0], { ...official, dailyDisplay: N(2) });
});
test("regular view keeps the official whole-day volume when after minutes are missing", () => {
  const rows = krDailyDisplay([{ ...official, dailyDisplay: DF(1) }], "regular");
  const render = deskFormingRender({ rows, timeframe: "D", theme: "light", market: "kr", forming: null });
  assert.equal(render.candles.length, 1); assert.equal(render.volumes[0].value, 11501250);
});

// R2-G4UI badge + v2.2 wording: shown days drawn with the regular candle counted by reason;
// the failure notice chosen by what is actually shown; the version notice when unsupported.
test("after-view status: missing days, failure wording by what is shown, version notice", () => {
  const past: DeskCandle = { ...official, time: official.time - 86400, dailyDisplay: undefined };
  const recent: DeskCandle = { ...official, dailyDisplay: V(150, 3, "2026-10-02T11:30:00Z") };
  const quiet: DeskCandle = { ...official, time: official.time + 86400, dailyDisplay: N(4) };
  const old: DeskCandle = { ...official, time: official.time - 400 * 86400, dailyDisplay: O(5) };
  const status = krAfterViewStatus([old, past, recent, quiet]);
  assert.equal(status.warning, "장후 미반영 2일 · 정규장 값 표시 (불러오는 중 1 · 제공 범위 밖 1)");
  assert.match(status.basis ?? "", /^장후 조회 기준 /);
  assert.equal(krAfterViewStatus([recent, quiet]).warning, null);
  assert.equal(krAfterViewStatus([recent], new Set([recent.time])).warning, "장후 재조회 실패 · 마지막 확인 값 표시");
  assert.equal(krAfterViewStatus([past], new Set([past.time])).warning, "장후 미반영 1일 · 정규장 값 표시 (불러오는 중 1) · 장후 재조회 실패");
  // Unsupported: no after value is shown, so even a stored value gets the short failure notice.
  assert.equal(krAfterViewStatus([{ ...recent, dailyDisplay: undefined }], new Set([recent.time]), "unsupported").warning, `${KR_VERSION_MISMATCH} · 장후 재조회 실패`);
  assert.equal(krAfterViewStatus([recent], new Set(), "unsupported").warning, KR_VERSION_MISMATCH);
});

test("visible span follows the chart's logical range over the rows", async () => {
  const { krVisibleDateSpan } = await import("./kr-daily-display");
  const rows = [0, 1, 2, 3].map(i => ({ ...official, time: official.time + i * 86400 }));
  assert.deepEqual(krVisibleDateSpan(rows, { from: 1.4, to: 2.2 }), { from: "20261003", to: "20261005" });
  assert.deepEqual(krVisibleDateSpan(rows, { from: -5, to: 99 }), { from: "20261002", to: "20261005" });
  assert.equal(krVisibleDateSpan(rows, null), null);
});

// The range request asks its own dates, returns the top-level boot meta (AC6: also with no rows),
// an answer for another venue/stock is refused, and a bar outside the asked dates is not used.
test("the visible span is asked with its own dates; meta, identity and dates are checked", async (t) => {
  const { getKrDailyDisplayRange } = await import("@/lib/api/market");
  const original = globalThis.fetch;
  t.after(() => { globalThis.fetch = original; });
  let asked: URL | null = null;
  const bar = (ts: number, close: number) => ({ ts, date: "", o: 1, h: 1, l: 1, c: 1, v: 1, unsettled: false, daily_display: V(close, 9) });
  let body: Record<string, unknown> = { venue: "krx", period: "D", stock_code: "005930", after_display_protocol: 2, boot_id: A,
    candles: [bar(official.time, 72000)] }; // 20261002
  globalThis.fetch = (async (input: RequestInfo | URL) => { asked = new URL(String(input)); return Response.json(body); }) as typeof fetch;
  const fetched = await getKrDailyDisplayRange("005930", "20260930", "20261002");
  const url = asked as URL | null;
  assert.equal(url?.pathname, "/api/markets/realtime/daily-candles/005930");
  assert.deepEqual(Object.fromEntries(url!.searchParams), { market: "J", period: "D", from: "20260930", to: "20261002", daily_display_from: "20260930" });
  assert.equal(krResponseBoot(fetched.meta), A);
  assert.equal(fetched.byTime.get(official.time)?.after_close, 72000);
  body = { ...body, candles: [bar(official.time - 3 * 86400, 900), bar(official.time, 72000), bar(official.time + 86400, 900)] };
  assert.deepEqual([...(await getKrDailyDisplayRange("005930", "20260930", "20261002")).byTime.keys()], [official.time]);
  body = { venue: "krx", period: "D", stock_code: "005930", candles: [] };
  assert.equal(krResponseBoot((await getKrDailyDisplayRange("005930", "20260930", "20261002")).meta), null);
  for (const wrong of [{ venue: "nxt", period: "D", stock_code: "005930" }, { venue: "krx", period: "W", stock_code: "005930" }, { venue: "krx", period: "D", stock_code: "000660" }]) {
    body = { ...wrong, candles: [bar(official.time, 900)] };
    await assert.rejects(getKrDailyDisplayRange("005930", "20260930", "20261002"));
  }
  // No stock_code (an older gateway): proves nothing, but is no failure (Astra r2 R2-3).
  body = { venue: "krx", period: "D", candles: [bar(official.time, 900)] };
  assert.deepEqual((await getKrDailyDisplayRange("005930", "20260930", "20261002")).byTime.size, 0);
});

// C1 G4UI-FLICKER (61s x2): the same observation redelivered with an in-progress answer between.
test("C1: a background re-query in progress never takes back a shown value", () => {
  const rows: DeskCandle[] = [{ ...official, time: T, high: 110, low: 90, close: 100 }];
  let kept = NO_KR_AFTER_KEPT;
  const timeline = [] as string[];
  for (const [seq, answer] of [[1, V(150, 3)], [2, L], [3, V(150, 3)]] as const) {
    kept = keepKrDailyDisplay(kept, [[T, answer, seq, A]], A);
    const shown = mergeKrDailyDisplay(rows, kept.byTime);
    const status = krAfterViewStatus(shown, kept.refreshFailed);
    timeline.push(`${krDailyDisplay(shown, "after")[0].close}|${status.warning}|${status.basis}`);
  }
  assert.equal(new Set(timeline).size, 1, JSON.stringify(timeline));
  assert.match(timeline[0], /^150\|null\|장후 조회 기준 11\. 13\. 17:00$/);
});

// Every screen-side counterexample under one rule: active boot only; value by answer_version
// within a boot (a newly confirmed boot's answer replaces); failure notice by send number.
// [name, answers in ARRIVAL order as [send, display, boot], active boot, expected shown, failed]
test("ordering table: C, D and K cases on the screen", () => {
  type Row = [string, [number, KrDailyDisplay, string | null][], string | null, string, boolean];
  const table: Row[] = [
    ["C2 FAIL-NOTICE: failures until a later finished answer", [[1, V(180, 5), A], [2, KR_RANGE_FAILED, null], [3, L, A], [4, KR_RANGE_FAILED, null], [6, V(190, 8), A]], A, "190", false],
    ["C2 ... still failed before it", [[1, V(180, 5), A], [2, KR_RANGE_FAILED, null], [3, L, A], [4, KR_RANGE_FAILED, null]], A, "180", true],
    ["C3 OLD-OUTSIDE refold: cached row (v2) after beyond range (v9)", [[1, V(150, 2), A], [2, O(9), A], [1, V(150, 2), A]], A, O(9).reason, false],
    ["C4 UNTIMED-FIRST: beyond range first, older version late", [[2, O(9), A], [1, V(140, 3), A]], A, O(9).reason, false],
    ["C5/C6 re-entry: beyond range (v2) then a new read (v3)", [[1, V(180, 1), A], [2, O(2), A], [3, V(180, 3), A]], A, "180", false],
    ["C7 INITIAL-FAILURE: no value, failure kept through in-progress and so-far", [[1, L, A], [2, KR_RANGE_FAILED, null], [3, L, A], [4, S(4), A]], A, KR_RANGE_FAILED.reason, true],
    ["C7 ... then a later finished answer", [[1, L, A], [2, KR_RANGE_FAILED, null], [3, L, A], [4, S(4), A], [5, V(150, 5), A]], A, "150", false],
    ["C8 LATE-SUCCESS larger version: value changes, failure stays", [[1, V(150, 3), A], [3, KR_RANGE_FAILED, null], [2, V(140, 4), A]], A, "140", true],
    ["C8 LATE-SUCCESS smaller version: value and failure stay", [[1, V(150, 3), A], [3, KR_RANGE_FAILED, null], [2, V(140, 2), A]], A, "150", true],
    ["C9 SEND-ORDER≠SNAPSHOT: v4 then v3 late", [[1, V(160, 4), A], [2, V(150, 3), A]], A, "160", false],
    ["C10/D5 retired boot's late answer (first seen or not)", [[1, V(160, 1), B], [2, V(140, 99), A]], B, "160", false],
    ["C10 retired boot's finished answer does not clear a failure", [[1, V(160, 1), B], [2, KR_RANGE_FAILED, null], [3, V(170, 99), A]], B, "160", true],
    ["C13 beyond range repeated: same version", [[1, O(7), A], [2, O(7), A]], A, O(7).reason, false],
    ["C14 confirmed no-trade then in-progress", [[1, N(6), A], [2, L, A]], A, N(6).reason, false],
    ["C15 server version decides, not send order", [[2, V(150, 3), A], [1, V(160, 4), A]], A, "160", false],
    ["AC5 new boot's v1 is accepted (no comparison with another boot)", [[1, V(140, 99), A]], A, "140", false],
    ["D6 no protocol: nothing is used", [[1, V(150, 3), null]], A, "-", false],
    ["K6 data HTTP failure is a failure, not a protocol answer", [[1, V(150, 3), A], [2, KR_RANGE_FAILED, null]], A, "150", true],
    ["server failure answer of the active boot marks", [[1, V(150, 3), A], [2, DF(4), A]], A, "150", true],
    ["failure folded again from its cached row; a later finished answer clears", [[1, V(150, 3), A], [2, DF(4), A], [2, DF(4), A], [3, V(160, 5), A]], A, "160", false],
    ["failure older than the shown value arriving late", [[2, V(150, 3), A], [1, KR_RANGE_FAILED, null]], A, "150", false],
    ["no-trade, failure: same notice whatever the kept answer", [[1, N(3), A], [2, KR_RANGE_FAILED, null]], A, N(3).reason, true],
    ["new date finishes once", [[1, L, A], [2, L, A], [3, V(150, 3), A], [4, L, A], [5, L, A]], A, "150", false],
    ["so-far, then value", [[1, S(1), A], [2, V(150, 2), A]], A, "150", false],
    ["value, then so-far", [[1, V(150, 2), A], [2, S(3), A]], A, "150", false],
    ["in-progress, then so-far", [[1, L, A], [2, S(1), A]], A, S(1).reason, false],
  ];
  for (const [name, answers, active, shown, failed] of table) {
    const k = fold(answers.map(([seq, d, boot]) => [D, d, seq, boot] as const), active);
    assert.equal(show(k.byTime.get(D)?.d), shown, name);
    assert.equal(k.refreshFailed.has(D), failed, name);
  }
  // AC5: a value shown from boot A (v99) stays read-only until the confirmed boot B answers v1.
  const fromA = fold([[D, V(140, 99), 1, A]], A);
  const switched = keepKrDailyDisplay(fromA, [[D, V(160, 1), 2, B]], B);
  assert.deepEqual([show(keepKrDailyDisplay(fromA, [], B).byTime.get(D)?.d), show(switched.byTime.get(D)?.d)], ["140", "160"]);
  // Shared empty state untouched; dates independent.
  assert.equal(NO_KR_AFTER_KEPT.byTime.size + NO_KR_AFTER_KEPT.okSeq.size + NO_KR_AFTER_KEPT.refreshFailed.size, 0);
  const two = fold([[T, V(195, 1), 1, A], [D, O(2), 1, A], [T, KR_RANGE_FAILED, 2, null]], A);
  assert.deepEqual([show(two.byTime.get(T)?.d), two.refreshFailed.has(T), show(two.byTime.get(D)?.d), two.refreshFailed.has(D)], ["195", true, O(2).reason, false]);
});

// C failure-notice transitions (v2.1 table), short or long by what is shown.
test("failure notice transitions follow the table, short or long by what is shown", () => {
  const row: DeskCandle = { ...official, time: D };
  const notice = (k: KrAfterKept) => krAfterViewStatus(mergeKrDailyDisplay([row], k.byTime), k.refreshFailed).warning ?? "";
  const failedNoValue = fold([[D, KR_RANGE_FAILED, 2, null]], A);
  assert.match(notice(failedNoValue), /장후 재조회 실패$/);
  const lateFinished = keepKrDailyDisplay(failedNoValue, [[D, V(150, 3), 1, A]], A); // s < failed send: shown, still failed
  assert.match(notice(lateFinished), /장후 재조회 실패 · 마지막 확인 값 표시$/);
  const cleared = keepKrDailyDisplay(lateFinished, [[D, V(150, 3), 3, A]], A);
  assert.doesNotMatch(notice(cleared), /재조회 실패/);
  const lateFailure = keepKrDailyDisplay(cleared, [[D, KR_RANGE_FAILED, 2, null]], A); // s <= okSeq
  assert.doesNotMatch(notice(lateFailure), /재조회 실패/);
});

// One counter for every path: the shared daily poll request is numbered when it is sent, and a
// range request sent after it gets a larger number.
test("poll and range requests take their send numbers from one counter", async (t) => {
  const { sharedKrDailyRequest } = await import("./kr-daily-request");
  const { nextKrDisplaySeq } = await import("./kr-daily-display");
  const original = globalThis.fetch;
  t.after(() => { globalThis.fetch = original; });
  globalThis.fetch = (async () => Response.json({ venue: "krx", period: "D", stock_code: "005930", candles: [] })) as typeof fetch;
  const first = await sharedKrDailyRequest("005930", "J", "D");
  const range = nextKrDisplaySeq();
  const second = await sharedKrDailyRequest("005930", "J", "D");
  assert.ok(first.displaySeq < range && range < second.displaySeq, JSON.stringify({ first: first.displaySeq, range, second: second.displaySeq }));
});
