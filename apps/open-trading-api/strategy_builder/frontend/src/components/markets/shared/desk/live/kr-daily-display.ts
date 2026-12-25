import type { DeskCandle } from "../types";
import { createListenerHub } from "@/generated/frontend-shared/utils/listener-hub";
import { KR_SESSION_TO_VENUE } from "@/lib/api/session-authority";
// KRX D (2026-10-22): price = regular session, volume = whole trading day.
// The regular view is the official bar. The after view combines the CURRENT official row with
// the after-hours observation alone (after_obs, DESIGN-G4UI-ORDERING v2.2 §1): high = max,
// low = min, close = the last traded after-hours close, else the official close. A kept
// observation therefore never hides a later correction of the official bar.
export function krDailyDisplay(rows: DeskCandle[], view: "regular" | "after"): DeskCandle[] {
  return rows.map((row) => {
    const o = row.dailyDisplay?.after_obs;
    if (!o || view !== "after") return row;
    return { ...row, high: Math.max(row.high, o.high), low: Math.min(row.low, o.low), close: o.close };
  });
}

export type KrDailyDisplay = NonNullable<DeskCandle["dailyDisplay"]>;

/** KST calendar date (YYYYMMDD) of a daily row's time. */
export const krRowDate = (time: number) => new Date((time + 9 * 3600) * 1000).toISOString().slice(0, 10).replaceAll("-", "");

/**
 * AC6: whose answer a daily-candles response is. Every answer names its axis (venue) and period —
 * the gateway has always sent both — and since 2026-10-21 (e76cffb0) also its stock.
 *  "other":    it names another stock, axis or period (or no axis/period): not this request's
 *              answer. The request failed; none of its rows — official or after-hours — is shown.
 *  "unproven": right axis and period but no stock_code (an older gateway): its official rows
 *              stand; it carries no after-hours display (that needs the stock proven) and is no
 *              failure either.
 *  "proven":   stock, axis and period all match.
 * The stock matches only when stock_code is exactly the code the gateway answers for the requested
 * one (krGatewayStockCode): no further normalization — 0A5930 is another stock than 005930.
 * Used by every request that can carry after-hours displays (shared poll, history page, range).
 */
export function krAnswerIdentity(response: { stock_code?: unknown; venue?: unknown; period?: unknown }, code: string, venue: string, period: string): "proven" | "unproven" | "other" {
  if (response.venue !== venue || response.period !== period) return "other";
  if (response.stock_code === undefined || response.stock_code === null) return "unproven";
  const asked = krGatewayStockCode(code);
  return asked !== "" && response.stock_code === asked ? "proven" : "other";
}

/**
 * The stock_code the gateway answers for a requested code — its normalizeStockCode
 * (api-gateway-go/handlers/market_support.go:70, echoed by market_daily_live.go): trim, upper case,
 * drop a leading A only when the rest is all digits, left-pad all-digit codes to six (longer: none).
 * Letters inside a code are kept: KRX short codes may be alphanumeric.
 */
export function krGatewayStockCode(code: string): string {
  let c = code.trim().toUpperCase();
  if (/^A\d+$/.test(c)) c = c.slice(1);
  if (!/^\d+$/.test(c)) return c;
  return c.length > 6 ? "" : c.padStart(6, "0");
}

/** Axis (venue) a KR session market's answers name. */
export const KR_MARKET_VENUE = KR_SESSION_TO_VENUE;

/** AC6: a bar's display is used only inside the dates the request asked for (YYYYMMDD, inclusive). */
export const krInDateSpan = (time: number, from: string, to: string) => { const date = krRowDate(time); return date >= from && date <= to; };

/** First and last date of the rows the chart shows (logical range clamped to the rows). */
export function krVisibleDateSpan(rows: readonly DeskCandle[], range: { from: number; to: number } | null): { from: string; to: string } | null {
  if (!range || !rows.length) return null;
  const first = Math.min(rows.length - 1, Math.max(0, Math.floor(range.from)));
  const last = Math.min(rows.length - 1, Math.max(0, Math.ceil(range.to)));
  if (last < first) return null;
  return { from: krRowDate(rows[first].time), to: krRowDate(rows[last].time) };
}

/** Rows drawn with the after-hours display the view keeps for them (see keepKrDailyDisplay). */
export function mergeKrDailyDisplay(rows: DeskCandle[], kept: ReadonlyMap<number, { d: KrDailyDisplay }>): DeskCandle[] {
  return rows.map(row => { const k = kept.get(row.time); return { ...row, dailyDisplay: k?.d }; });
}

const OUT_OF_RANGE = "공급자 제공 범위 밖(분봉 보관 1년)";
const LOADING = "미확보(불러오는 중)";
/** A finished answer for the date: a value, a confirmed no-trade window, or beyond the provider range. */
const finished = (d: KrDailyDisplay) => d.after_close != null || d.reason === "장후 거래 없음" || d.reason === OUT_OF_RANGE;
const soFar = (d: KrDailyDisplay) => d.after_close == null && d.reason === "장후 거래 아직 없음";

/**
 * One send counter for every request that can carry after-hours displays (the shared daily
 * poll, history pages and the after view's range requests). It orders only the failure
 * notice (C); which value is shown (B) is ordered by the server's answer_version.
 */
let krDisplaySeq = 0;
export const nextKrDisplaySeq = () => ++krDisplaySeq;

/**
 * The latest failed send of the shared krx D poll, with the dates the poll's answers carry (its last
 * proven answer). boot null: the request itself failed (HTTP/transport, or an answer that is not
 * this request's, AC6) — folded like a failed range request (C). boot set: a proven HTTP 200
 * failure answer of that boot — it counts only while that boot is the confirmed one (v2.2 §4.3).
 * Cancellation by its own consumers is no failure.
 */
export type KrPollFailure = { readonly code: string; readonly seq: number; readonly times: readonly number[]; readonly boot: string | null };
let krPollFailure: KrPollFailure | null = null;
const krPollFailureListeners = createListenerHub();
export function krNotePollFailure(failure: KrPollFailure) {
  krPollFailure = failure;
  krPollFailureListeners.notify();
}
export const krPollFailureSnapshot = () => krPollFailure;
export function krPollFailureSubscribe(listener: () => void) {
  return krPollFailureListeners.subscribe(listener);
}

/** One answer folded into the view: [bar time, display, send number, boot id of its response]. */
export type KrAnswer = readonly [number, KrDailyDisplay, number, string | null];

/**
 * Per date: the display shown (with the boot and version it came from), the latest send that
 * brought a finished answer (okSeq) and the latest failed send after it (failSeq). failed =
 * failSeq present. Kept regardless of whether a value is shown.
 */
export type KrAfterKept = {
  byTime: ReadonlyMap<number, { d: KrDailyDisplay; boot: string | null }>;
  okSeq: ReadonlyMap<number, number>;
  refreshFailed: ReadonlyMap<number, number>;
};
export const NO_KR_AFTER_KEPT: KrAfterKept = { byTime: new Map(), okSeq: new Map(), refreshFailed: new Map() };

/** Folded for every date of a range request that failed (HTTP/transport): not tied to a boot. */
export const KR_RANGE_FAILED: KrDailyDisplay = { after_high: null, after_low: null, after_close: null, reason: "미확보(장후 범위 조회 실패)", query_as_of: null, quoted_at: null };

/**
 * Fold answers into what the after view shows (DESIGN-G4UI-ORDERING v2.2 §4.2-4.3). `active`
 * is the boot confirmed by the protocol check; answers from any other boot (or none) are not
 * used at all — they only prompt a check, elsewhere.
 *  B: a finished answer replaces the shown one when it is from another boot (the confirmed new
 *     boot) or has a larger answer_version; same or smaller version = redelivery / refold /
 *     late older answer: no change. Non-finished answers only fill a date with no finished one.
 *  C: a failed send s (HTTP failure or failure answer) marks the date when s > okSeq; a finished
 *     answer from send s sets okSeq and clears the mark only when s > the failed send.
 */
export function keepKrDailyDisplay(prev: KrAfterKept, incoming: Iterable<KrAnswer>, active: string | null): KrAfterKept {
  let byTime = prev.byTime as Map<number, { d: KrDailyDisplay; boot: string | null }>;
  let okSeq = prev.okSeq as Map<number, number>, failed = prev.refreshFailed as Map<number, number>, copied = false;
  const write = () => { if (!copied) { byTime = new Map(byTime); okSeq = new Map(okSeq); failed = new Map(failed); copied = true; } };
  for (const [time, d, seq, boot] of incoming) {
    const shown = byTime.get(time);
    const shownFinished = !!shown && finished(shown.d);
    if (d === KR_RANGE_FAILED || (boot !== null && boot === active && !finished(d) && d.reason !== LOADING && !soFar(d))) {
      if (seq > (okSeq.get(time) ?? -Infinity) && seq > (failed.get(time) ?? -Infinity)) { write(); failed.set(time, seq); }
      if (!shownFinished && shown?.d !== d) { write(); byTime.set(time, { d, boot }); }
      continue;
    }
    if (boot === null || boot !== active) continue;
    if (finished(d)) {
      if (seq > (okSeq.get(time) ?? -Infinity)) { write(); okSeq.set(time, seq); }
      const mark = failed.get(time);
      if (mark !== undefined && seq > mark) { write(); failed.delete(time); }
      if (!shownFinished || shown.boot !== boot || (d.answer_version ?? 0) > (shown.d.answer_version ?? 0)) { write(); byTime.set(time, { d, boot }); }
    } else if (d.reason === LOADING) {
      if (!shown) { write(); byTime.set(time, { d, boot }); }
    } else if (!shownFinished && !failed.has(time) && shown?.d !== d) {
      write(); byTime.set(time, { d, boot }); // "장후 거래 아직 없음"
    }
  }
  return copied ? { byTime, okSeq, refreshFailed: failed } : prev;
}

/** Displays the rows carry (live poll / history page) with their request's send number and boot. */
export const krRowDisplays = (rows: readonly DeskCandle[]): KrAnswer[] =>
  rows.flatMap(row => row.dailyDisplay ? [[row.time, row.dailyDisplay, row.dailyDisplaySeq ?? 0, row.dailyDisplayBoot ?? null] as const] : []);

/** Shared protocol boot-id guard (32 lowercase hex). */
export const KR_BOOT_ID_PATTERN = /^[0-9a-f]{32}$/;
export const isKrBootId = (value: unknown): value is string =>
  typeof value === "string" && KR_BOOT_ID_PATTERN.test(value);

/** Top-level boot id of a daily-candles response; null when it does not speak protocol 2. */
export const krResponseBoot = (response: { after_display_protocol?: unknown; boot_id?: unknown }): string | null =>
  response.after_display_protocol === 2 && isKrBootId(response.boot_id) ? response.boot_id : null;

export const KR_VERSION_MISMATCH = "서버 버전이 달라 장후 값을 표시하지 않음";

/**
 * After view badge facts from the rows on screen. In "unsupported" mode no after-hours value is
 * shown: the fixed version notice, plus the short failure notice if a date's re-query failed.
 * Otherwise: shown days still drawn with the regular candle, counted by reason (a confirmed
 * no-trade day is not missing), and the failure notice chosen by what is actually shown — a
 * failed date showing a finished answer gets " · 마지막 확인 값 표시".
 */
export function krAfterViewStatus(rows: readonly DeskCandle[], refreshFailed: { has(time: number): boolean } = new Set<number>(), mode: "supported" | "unsupported" | "unknown" = "supported"): { warning: string | null; title: string; basis: string | null } {
  const failedRows = rows.filter(row => refreshFailed.has(row.time));
  if (mode === "unsupported") {
    return { warning: [KR_VERSION_MISMATCH, failedRows.length ? "장후 재조회 실패" : ""].filter(Boolean).join(" · "), title: KR_VERSION_MISMATCH, basis: null };
  }
  let loading = 0, unavailable = 0, outOfRange = 0, soFarDays = 0;
  const reasons = new Set<string>();
  let basis: string | null = null;
  for (const row of rows) {
    const d = row.dailyDisplay;
    if (d?.query_as_of) basis = d.query_as_of;
    if (d && d.after_close != null) continue;
    if (d?.reason === "장후 거래 없음") continue;
    if (d?.reason === "장후 거래 아직 없음") { soFarDays++; continue; }
    if (!d || d.reason === LOADING) loading++;
    else if (d.reason === OUT_OF_RANGE) outOfRange++;
    else unavailable++;
    if (d?.reason) reasons.add(d.reason);
  }
  if (failedRows.length) reasons.add("장후 재조회 실패");
  const shownFinished = failedRows.some(row => row.dailyDisplay && finished(row.dailyDisplay));
  const missing = loading + unavailable + outOfRange;
  const parts = [loading && `불러오는 중 ${loading}`, unavailable && `미확보 ${unavailable}`, outOfRange && `제공 범위 밖 ${outOfRange}`].filter(Boolean);
  const warnings = [missing ? `장후 미반영 ${missing}일 · 정규장 값 표시${parts.length ? ` (${parts.join(" · ")})` : ""}` : "",
    failedRows.length ? `장후 재조회 실패${shownFinished ? " · 마지막 확인 값 표시" : ""}` : ""].filter(Boolean);
  return {
    warning: warnings.length ? warnings.join(" · ") : null,
    title: [...reasons].join(" · "),
    basis: basis ? `장후 조회 기준 ${new Date(basis).toLocaleString("ko-KR", { timeZone: "Asia/Seoul", month: "numeric", day: "numeric", hour: "2-digit", minute: "2-digit", hour12: false })}${soFarDays ? " · 장후 거래 아직 없음" : ""}` : null,
  };
}
