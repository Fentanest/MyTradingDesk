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

/** Rows with the after-hours display fetched for the visible span; a fetched value replaces the row's. */
export function mergeKrDailyDisplay(rows: DeskCandle[], fetched: ReadonlyMap<number, KrDailyDisplay>): DeskCandle[] {
  if (!fetched.size) return rows;
  return rows.map(row => { const d = fetched.get(row.time); return d ? { ...row, dailyDisplay: d } : row; });
}

const OUT_OF_RANGE = "공급자 제공 범위 밖(분봉 보관 1년)";

/**
 * After view: which shown days still draw the regular-session candle because no after-hours
 * value is known, and why. A confirmed no-trade day ("장후 거래 없음") is not missing — its
 * after-hours candle is the regular one. A row with no display at all is still being acquired.
 */
export function krAfterViewStatus(rows: readonly DeskCandle[], fetchFailed = false): { warning: string | null; title: string; basis: string | null } {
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
  const missing = loading + unavailable + outOfRange;
  const parts = [loading && `불러오는 중 ${loading}`, unavailable && `미확보 ${unavailable}`, outOfRange && `제공 범위 밖 ${outOfRange}`, fetchFailed && "범위 조회 실패"].filter(Boolean);
  return {
    warning: missing || fetchFailed ? `장후 미반영 ${missing}일 · 정규장 값 표시${parts.length ? ` (${parts.join(" · ")})` : ""}` : null,
    title: [...reasons].join(" · "),
    basis: basis ? `장후 조회 기준 ${new Date(basis).toLocaleString("ko-KR", { timeZone: "Asia/Seoul", month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit", hour12: false })}${soFar ? " · 장후 거래 아직 없음" : ""}` : null,
  };
}
