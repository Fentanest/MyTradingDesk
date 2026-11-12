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

/** What the after view shows per bar time, and the dates whose later re-query failed. */
export type KrAfterKept = { byTime: ReadonlyMap<number, KrDailyDisplay>; refreshFailed: ReadonlySet<number> };

/**
 * A query in progress and the last confirmed display have different lifetimes. The server
 * answers "미확보(불러오는 중)" whenever it is re-acquiring a date (its live value lives 20s
 * after delivery, the view asks every 60s), so:
 *  - an in-progress answer never replaces anything the view already shows for that date;
 *  - only a finished answer (value / confirmed no-trade / beyond range) replaces a kept value,
 *    never an older one (query_as_of), and it keeps its own query time;
 *  - "장후 거래 아직 없음" (open window) fills a date that has no finished answer;
 *  - a failed re-query of a date that shows an answer keeps the answer and marks the date.
 */
export function keepKrDailyDisplay(prev: KrAfterKept, incoming: Iterable<readonly [number, KrDailyDisplay]>): KrAfterKept {
  let byTime = prev.byTime as Map<number, KrDailyDisplay>, failed = prev.refreshFailed as Set<number>, copied = false;
  const write = () => { if (!copied) { byTime = new Map(byTime); failed = new Set(failed); copied = true; } };
  for (const [time, d] of incoming) {
    const kept = byTime.get(time);
    if (d.after_close == null && d.reason === LOADING) {
      if (!kept) { write(); byTime.set(time, d); }
    } else if (finished(d)) {
      const older = kept && finished(kept) && kept.query_as_of && d.query_as_of && Date.parse(d.query_as_of) < Date.parse(kept.query_as_of);
      if (!older) { write(); byTime.set(time, d); failed.delete(time); }
    } else if (soFar(d)) {
      if (!kept || !finished(kept)) { write(); byTime.set(time, d); failed.delete(time); }
    } else if (kept && (finished(kept) || soFar(kept))) {
      if (!failed.has(time)) { write(); failed.add(time); }
    } else {
      write(); byTime.set(time, d);
    }
  }
  return copied ? { byTime, refreshFailed: failed } : prev;
}

/** Display objects the rows already carry (live poll / history page), by bar time. */
export const krRowDisplays = (rows: readonly DeskCandle[]) => rows.flatMap(row => row.dailyDisplay ? [[row.time, row.dailyDisplay] as const] : []);

/**
 * After view: which shown days still draw the regular-session candle because no after-hours
 * value is known, and why. A confirmed no-trade day ("장후 거래 없음") is not missing — its
 * after-hours candle is the regular one. A row with no display at all is still being acquired.
 */
export function krAfterViewStatus(rows: readonly DeskCandle[], fetchFailed = false, refreshFailed: ReadonlySet<number> = new Set()): { warning: string | null; title: string; basis: string | null } {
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
  if (fetchFailed) reasons.add("장후 범위 조회 실패");
  // One fixed wording for a failed re-query, whatever the kept value is (value, no trade, ...).
  const refreshFail = fetchFailed || rows.some(row => refreshFailed.has(row.time));
  const missing = loading + unavailable + outOfRange;
  const parts = [loading && `불러오는 중 ${loading}`, unavailable && `미확보 ${unavailable}`, outOfRange && `제공 범위 밖 ${outOfRange}`].filter(Boolean);
  const warnings = [missing ? `장후 미반영 ${missing}일 · 정규장 값 표시${parts.length ? ` (${parts.join(" · ")})` : ""}` : "", refreshFail ? "장후 재조회 실패 · 마지막 확인 값 표시" : ""].filter(Boolean);
  return {
    warning: warnings.length ? warnings.join(" · ") : null,
    title: [...reasons].join(" · "),
    basis: basis ? `장후 조회 기준 ${new Date(basis).toLocaleString("ko-KR", { timeZone: "Asia/Seoul", month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit", hour12: false })}${soFar ? " · 장후 거래 아직 없음" : ""}` : null,
  };
}
