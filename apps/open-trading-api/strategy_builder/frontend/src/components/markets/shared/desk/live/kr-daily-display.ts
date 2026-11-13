import type { DeskCandle } from "../types";
// KRX D (2026-10-22): price = regular session, volume = whole trading day.
// The regular view is the official bar; only the after view replaces H/L/C.
export function krDailyDisplay(rows: DeskCandle[], view: "regular" | "after"): DeskCandle[] {
  return rows.map((row) => {
    const d = row.dailyDisplay;
    if (!d || view !== "after") return row;
    return { ...row, high:d.after_high??row.high, low:d.after_low??row.low, close:d.after_close??row.close };
  });
}

export type KrDailyDisplay = NonNullable<DeskCandle["dailyDisplay"]>;

/** KST calendar date (YYYYMMDD) of a daily row's time. */
export const krRowDate = (time: number) => new Date((time + 9 * 3600) * 1000).toISOString().slice(0, 10).replaceAll("-", "");

/** First and last date of the rows the chart shows (logical range clamped to the rows). */
export function krVisibleDateSpan(rows: readonly DeskCandle[], range: { from: number; to: number } | null): { from: string; to: string } | null {
  if (!range || !rows.length) return null;
  const first = Math.min(rows.length - 1, Math.max(0, Math.floor(range.from)));
  const last = Math.min(rows.length - 1, Math.max(0, Math.ceil(range.to)));
  if (last < first) return null;
  return { from: krRowDate(rows[first].time), to: krRowDate(rows[last].time) };
}

/** Rows drawn with the after-hours display the view keeps for them (see keepKrDailyDisplay). */
export function mergeKrDailyDisplay(rows: DeskCandle[], kept: ReadonlyMap<number, KrDailyDisplay>): DeskCandle[] {
  if (!kept.size) return rows;
  return rows.map(row => { const d = kept.get(row.time); return d ? { ...row, dailyDisplay: d } : row; });
}

const OUT_OF_RANGE = "공급자 제공 범위 밖(분봉 보관 1년)";
const LOADING = "미확보(불러오는 중)";
/** A finished answer for the date: a value, a confirmed no-trade window, or beyond the provider range. */
const finished = (d: KrDailyDisplay) => d.after_close != null || d.reason === "장후 거래 없음" || d.reason === OUT_OF_RANGE;
const soFar = (d: KrDailyDisplay) => d.after_close == null && d.reason === "장후 거래 아직 없음";

/**
 * One send counter for every request that can carry after-hours displays (the shared daily
 * poll, history pages and the after view's range requests): the order of answers is the order
 * in which the screen sent the requests that produced them.
 */
let krDisplaySeq = 0;
export const nextKrDisplaySeq = () => ++krDisplaySeq;

/**
 * What the after view shows per bar time, plus the send number of the request behind it:
 * `formalSeq` for a finished answer shown, `shownSeq` for a non-finished display shown when
 * there is no finished answer, and `refreshFailed` (date -> send number of the latest failed
 * request after the shown finished answer), kept whether or not a value is shown.
 */
export type KrAfterKept = {
  byTime: ReadonlyMap<number, KrDailyDisplay>;
  formalSeq: ReadonlyMap<number, number>;
  shownSeq: ReadonlyMap<number, number>;
  refreshFailed: ReadonlyMap<number, number>;
};
export const NO_KR_AFTER_KEPT: KrAfterKept = { byTime: new Map(), formalSeq: new Map(), shownSeq: new Map(), refreshFailed: new Map() };

/** Shown for every date of a range request that failed (HTTP/transport), until a finished answer. */
export const KR_RANGE_FAILED: KrDailyDisplay = { after_high: null, after_low: null, after_close: null, reason: "미확보(장후 범위 조회 실패)", query_as_of: null, quoted_at: null };

/**
 * Fold answers into what the after view shows. Each answer carries the send number of the
 * request that produced it (a cached poll/history row folded again keeps its original number,
 * so it is not a newer answer). Per date:
 *  - a finished answer (value / confirmed no-trade / beyond range) from a request sent after
 *    the shown finished answer's request replaces it — whatever the server said before
 *    (beyond range, then a value again after a server clock step back, included); an answer
 *    from an earlier request that arrives late changes nothing. query_as_of is not used here;
 *  - a failed request (HTTP failure or a failure answer) sent after the shown finished answer
 *    marks the date, with or without a shown value; only a finished answer from a request sent
 *    after the failing one clears the mark. With no finished answer, the failure is shown;
 *  - in-progress ("미확보(불러오는 중)") and "장후 거래 아직 없음" answers never change a
 *    finished answer or a failure: in-progress only fills a date showing nothing, "아직 없음"
 *    replaces an older in-progress/아직 없음 display of a date that has neither.
 */
export function keepKrDailyDisplay(prev: KrAfterKept, incoming: Iterable<readonly [number, KrDailyDisplay, number]>): KrAfterKept {
  let byTime = prev.byTime as Map<number, KrDailyDisplay>, formalSeq = prev.formalSeq as Map<number, number>;
  let shownSeq = prev.shownSeq as Map<number, number>, failed = prev.refreshFailed as Map<number, number>, copied = false;
  const write = () => { if (!copied) { byTime = new Map(byTime); formalSeq = new Map(formalSeq); shownSeq = new Map(shownSeq); failed = new Map(failed); copied = true; } };
  for (const [time, d, seq] of incoming) {
    const formal = formalSeq.get(time) ?? -Infinity, failure = failed.get(time);
    if (finished(d)) {
      if (seq <= formal) continue;
      write(); byTime.set(time, d); formalSeq.set(time, seq); shownSeq.delete(time);
      if (failure !== undefined && seq > failure) failed.delete(time);
    } else if (d.after_close == null && d.reason === LOADING) {
      if (!byTime.has(time)) { write(); byTime.set(time, d); shownSeq.set(time, seq); }
    } else if (soFar(d)) {
      if (formal === -Infinity && failure === undefined && seq > (shownSeq.get(time) ?? -Infinity)) { write(); byTime.set(time, d); shownSeq.set(time, seq); }
    } else if (seq > formal && (failure === undefined || seq > failure)) {
      write(); failed.set(time, seq);
      if (formal === -Infinity) { byTime.set(time, d); shownSeq.set(time, seq); }
    }
  }
  return copied ? { byTime, formalSeq, shownSeq, refreshFailed: failed } : prev;
}

/** Displays the rows carry (live poll / history page) with their request's send number. */
export const krRowDisplays = (rows: readonly DeskCandle[]) => rows.flatMap(row => row.dailyDisplay ? [[row.time, row.dailyDisplay, row.dailyDisplaySeq ?? 0] as const] : []);

/**
 * After view: which shown days still draw the regular-session candle because no after-hours
 * value is known, and why. A confirmed no-trade day ("장후 거래 없음") is not missing — its
 * after-hours candle is the regular one. A row with no display at all is still being acquired.
 */
export function krAfterViewStatus(rows: readonly DeskCandle[], refreshFailed: { has(time: number): boolean } = new Set<number>()): { warning: string | null; title: string; basis: string | null } {
  let loading = 0, unavailable = 0, outOfRange = 0, soFar = 0;
  const reasons = new Set<string>();
  let basis: string | null = null;
  for (const row of rows) {
    const d = row.dailyDisplay;
    if (d?.query_as_of) basis = d.query_as_of;
    if (d && d.after_close != null) continue;
    if (d?.reason === "장후 거래 없음") continue;
    if (d?.reason === "장후 거래 아직 없음") { soFar++; continue; }
    if (!d || d.reason === "미확보(불러오는 중)") loading++;
    else if (d.reason === OUT_OF_RANGE) outOfRange++;
    else unavailable++;
    if (d?.reason) reasons.add(d.reason);
  }
  // One fixed wording for a failed re-query, whatever the kept value is (value, no trade, ...).
  const refreshFail = rows.some(row => refreshFailed.has(row.time));
  if (refreshFail) reasons.add("장후 재조회 실패");
  const missing = loading + unavailable + outOfRange;
  const parts = [loading && `불러오는 중 ${loading}`, unavailable && `미확보 ${unavailable}`, outOfRange && `제공 범위 밖 ${outOfRange}`].filter(Boolean);
  const warnings = [missing ? `장후 미반영 ${missing}일 · 정규장 값 표시${parts.length ? ` (${parts.join(" · ")})` : ""}` : "", refreshFail ? "장후 재조회 실패 · 마지막 확인 값 표시" : ""].filter(Boolean);
  return {
    warning: warnings.length ? warnings.join(" · ") : null,
    title: [...reasons].join(" · "),
    basis: basis ? `장후 조회 기준 ${new Date(basis).toLocaleString("ko-KR", { timeZone: "Asia/Seoul", month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit", hour12: false })}${soFar ? " · 장후 거래 아직 없음" : ""}` : null,
  };
}
