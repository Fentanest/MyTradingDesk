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
 * What the after view shows per bar time, the server-time stamp of each kept finished answer,
 * and the dates whose later re-query failed.
 */
export type KrAfterKept = { byTime: ReadonlyMap<number, KrDailyDisplay>; stamps: ReadonlyMap<number, number>; refreshFailed: ReadonlySet<number> };
export const NO_KR_AFTER_KEPT: KrAfterKept = { byTime: new Map(), stamps: new Map(), refreshFailed: new Set() };

/** Shown for every date of a range request that failed (HTTP/transport), until a finished answer. */
export const KR_RANGE_FAILED: KrDailyDisplay = { after_high: null, after_low: null, after_close: null, reason: "미확보(장후 범위 조회 실패)", query_as_of: null, quoted_at: null };

/**
 * Server-time stamp of a finished answer for the date of bar `time`: its query_as_of. The
 * server's query time for a date is never after that date's 20:30 KST cutoff (it asks with
 * min(now, cutoff)), and it answers "beyond range" (no query time) only a year after the date,
 * so an answer without query time is stamped just after the date's cutoff: after every dated
 * answer the server can give for that date. Defined from the answer and its date alone.
 */
function krAnswerStamp(time: number, d: KrDailyDisplay): number {
  const queried = d.query_as_of ? Date.parse(d.query_as_of) : NaN;
  if (Number.isFinite(queried)) return queried;
  const date = krRowDate(time);
  return Date.UTC(Number(date.slice(0, 4)), Number(date.slice(4, 6)) - 1, Number(date.slice(6, 8)), 11, 30) + 1; // 20:30 KST
}

/**
 * Fold answers received now into what the after view keeps showing. The caller passes only
 * answers newly received (range responses; poll/history rows not seen in the previous rows);
 * a cached row folded again is not a receipt. Order of a date's display:
 *  - a newly received finished answer (value / confirmed no-trade / beyond range) replaces the
 *    kept finished answer, unless its server-time stamp is earlier — then it is an old answer
 *    that arrived late and is ignored (equal stamps: the later receipt wins);
 *  - an in-progress answer ("미확보(불러오는 중)") changes nothing already kept (value or failure);
 *  - "장후 거래 아직 없음" (open window) fills a date that has no finished answer;
 *  - a failed (re-)query of a date that shows an answer keeps the answer and marks the date;
 *    only a finished answer for that date clears the mark.
 */
export function keepKrDailyDisplay(prev: KrAfterKept, incoming: Iterable<readonly [number, KrDailyDisplay]>): KrAfterKept {
  let byTime = prev.byTime as Map<number, KrDailyDisplay>, stamps = prev.stamps as Map<number, number>, failed = prev.refreshFailed as Set<number>, copied = false;
  const write = () => { if (!copied) { byTime = new Map(byTime); stamps = new Map(stamps); failed = new Set(failed); copied = true; } };
  for (const [time, d] of incoming) {
    const kept = byTime.get(time);
    if (d.after_close == null && d.reason === LOADING) {
      if (!kept) { write(); byTime.set(time, d); }
    } else if (finished(d)) {
      const stamp = krAnswerStamp(time, d);
      const keptStamp = kept && finished(kept) ? stamps.get(time) : undefined;
      if (keptStamp === undefined || stamp >= keptStamp) { write(); byTime.set(time, d); stamps.set(time, stamp); failed.delete(time); }
    } else if (soFar(d)) {
      if (!kept || !finished(kept)) { write(); byTime.set(time, d); }
    } else if (kept && (finished(kept) || soFar(kept))) {
      if (!failed.has(time)) { write(); failed.add(time); }
    } else if (kept !== d) {
      write(); byTime.set(time, d);
    }
  }
  return copied ? { byTime, stamps, refreshFailed: failed } : prev;
}

/** Display objects the rows already carry (live poll / history page), by bar time. */
export const krRowDisplays = (rows: readonly DeskCandle[]) => rows.flatMap(row => row.dailyDisplay ? [[row.time, row.dailyDisplay] as const] : []);

/** Only displays received since `before`: a cached history/poll row folded again is not a new answer. */
export function krNewRowDisplays(before: readonly DeskCandle[], rows: readonly DeskCandle[]) {
  const seen = new Set(before.map(row => row.dailyDisplay));
  return krRowDisplays(rows).filter(([, d]) => !seen.has(d));
}

/**
 * After view: which shown days still draw the regular-session candle because no after-hours
 * value is known, and why. A confirmed no-trade day ("장후 거래 없음") is not missing — its
 * after-hours candle is the regular one. A row with no display at all is still being acquired.
 */
export function krAfterViewStatus(rows: readonly DeskCandle[], refreshFailed: ReadonlySet<number> = new Set()): { warning: string | null; title: string; basis: string | null } {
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
