import type { MinuteDisplayObservation } from "@/lib/api/chart-observation";
import type { DeskCandle, DeskIndicators } from "../types";
import { buildDeskIndicatorsWithGaps } from "./indicators";

export type MinuteDisplayArrays = {
  official: DeskCandle[];
  display: DeskCandle[];
  indicators: DeskIndicators;
};

/** 공급자 0거래량 원문 행과 표시용 빈 칸은 숫자 대신 `-` 로 보인다(거래량은 0). */
export function isNoTradeRow(row: Pick<Partial<DeskCandle>, "estimate" | "volume" | "finality" | "origin"> | undefined): boolean {
  // Source distinguishes actual received ticks from provider V0 forming rows.
  return row != null && (row.estimate === "no_trade_display" || (row.volume === 0 && row.origin !== "live" && row.origin !== "socket_partial"));
}

/**
 * 차트 머리글 시/고/저/종 문구 — React 판독과 틱 경로의 DOM 직접 갱신이 **같은 함수**를 쓴다.
 * 무거래 행이면 값 대신 「-」(사용자 규칙), 값이 없으면 「―」.
 */
export function deskOhlcHeaderText(
  bar: Pick<Partial<DeskCandle>, "open" | "high" | "low" | "close"> | undefined,
  noTrade: boolean,
  price: (value: number) => string,
): string {
  const v = (value: number | undefined) => noTrade ? "-" : value == null ? "―" : price(value);
  return `시 ${v(bar?.open)} · 고 ${v(bar?.high)} · 저 ${v(bar?.low)} · 종 ${v(bar?.close)}`;
}

export function minuteEstimateTooltip(row: Pick<Partial<DeskCandle>, "estimate" | "estimatedMinuteCount" | "volume" | "finality" | "origin"> | undefined): string | null {
  if (row?.estimate === "no_trade_display") return "무거래 · 표시용 분봉 · 지표에서 제외";
  if (row?.estimate === "contains_estimated_minutes") {
    return `표시용 분봉 포함 ${row.estimatedMinuteCount ?? 0}분 · 실거래 기준`;
  }
  if (isNoTradeRow(row)) return "무거래";
  return null;
}

const MINUTE = 60;

/**
 * Market-common display projection. Every received row (including provider
 * zero-volume rows) is official input. Omitted minutes inside an observed
 * session window are drawn as flat display rows at the previous real close;
 * without a previous real close nothing is invented. Display rows never enter
 * official arrays or indicators.
 */
export function minuteDisplayArrays(
  realMinutes: readonly DeskCandle[],
  observation: MinuteDisplayObservation | null | undefined,
  minutes: number,
  officialRows?: readonly DeskCandle[],
  limit?: number,
  asOf?: number | null,
): MinuteDisplayArrays {
  if (!Number.isSafeInteger(minutes) || minutes <= 0) throw new Error("invalid minute interval");
  const span = minutes * MINUTE;
  const referenceTime = Number.isFinite(asOf) ? asOf! : observation?.api_authority_before;
  const real = [...realMinutes].sort((a, b) => a.time - b.time);
  const byTime = new Set(real.map(row => row.time));
  const projected: DeskCandle[] = [];
  if (observation) for (const session of observation.sessions) {
    let end = Math.min(session.window_end, session.api_authority_before, observation.api_authority_before);
    let start = Math.ceil(session.window_start / MINUTE) * MINUTE;
    // Minutes that were never received (session start not reached, pagination
    // unfinished) are a missing response, not an empty interval: slots stay
    // between the first and last received row of the window.
    const inWindow = real.filter(row => row.time >= start && row.time < end);
    if (!session.session_start_reached) {
      if (!inWindow.length) continue;
      start = inWindow[0].time;
    }
    if (!session.pagination_complete) {
      if (!inWindow.length) continue;
      end = Math.min(end, inWindow[inWindow.length - 1].time);
    }
    let previous: DeskCandle | undefined;
    let cursor = 0;
    for (let ts = start; ts < end; ts += MINUTE) {
      while (cursor < real.length && real[cursor].time <= ts) previous = real[cursor++];
      if (!previous || byTime.has(ts)) continue;
      const close = previous.close;
      projected.push({
        time: ts, open: close, high: close, low: close, close, volume: 0,
        tradingDate: session.trading_date, marketSession: previous.marketSession,
        displaySession: session.session, attribution: "confirmed", estimate: "no_trade_display",
      });
    }
  }
  const aggregate = (rows: readonly DeskCandle[], display: boolean): DeskCandle[] => {
    if (minutes === 1) return [...rows];
    const buckets = new Map<number, DeskCandle[]>();
    for (const row of rows) {
      const time = Math.floor(row.time / span) * span;
      const bucket = buckets.get(time) ?? [];
      bucket.push(row);
      buckets.set(time, bucket);
    }
    return [...buckets].sort(([a], [b]) => a - b).map(([time, bucket]) => {
      const trades = bucket.filter(row => row.estimate == null);
      const traded = trades.filter(row => row.volume > 0);
      const priced = traded.length ? traded : trades.length ? [trades[trades.length - 1]] : bucket;
      const first = traded[0] ?? trades[0] ?? bucket[0];
      const last = priced[priced.length - 1];
      const estimatedCount = bucket.length - trades.length;
      // V>0 raw rows alone give O/H/L/C; without any, the last raw close is flat.
      const flat = traded.length === 0;
      // Display-only estimates have no evidentiary weight. A real minute with
      // weaker evidence must still break indicator windows for the whole N bar.
      const weak = trades.find(row => row.evidenceState === "conflict") ??
        trades.find(row => row.evidenceState === "unavailable") ??
        trades.find(row => row.evidenceState === "forming") ??
        trades.find(row => row.evidenceState !== "final");
      const unconfirmed = trades.find(row => row.attribution !== "confirmed");
      const sameSession = trades.every(row => row.marketSession === first.marketSession && row.displaySession === first.displaySession && row.tradingDate === first.tradingDate);
      return {
        ...first, time,
        open: flat ? last.close : traded[0].open,
        high: flat ? last.close : Math.max(...priced.map(row => row.high)),
        low: flat ? last.close : Math.min(...priced.map(row => row.low)),
        close: last.close,
        volume: traded.reduce((total, row) => total + row.volume, 0),
        attribution: unconfirmed || !sameSession ? "unconfirmed" : first.attribution,
        attributionReason: unconfirmed?.attributionReason ?? (!sameSession ? "mixed_session_bucket" : first.attributionReason),
        evidenceState: weak ? weak.evidenceState ?? "unavailable" : first.evidenceState,
        evidenceReason: weak?.evidenceReason ?? first.evidenceReason,
        finality: (referenceTime != null && time + span > referenceTime) || trades.some(row => row.finality !== "final") ? "forming" : "final",
        marketSession: sameSession ? first.marketSession : null,
        tradingDate: sameSession ? first.tradingDate : undefined,
        ...(display && estimatedCount ? {
          estimate: trades.length ? "contains_estimated_minutes" as const : "no_trade_display" as const,
          estimatedMinuteCount: estimatedCount,
        } : {}),
      };
    });
  };
  const official = officialRows ? [...officialRows] : aggregate(real.filter(row => row.estimate == null), false);
  const projectedBars = aggregate([...real, ...projected].sort((a, b) => a.time - b.time), true);
  const aggregated = officialRows ? [...new Map([...officialRows, ...projectedBars].map(row => [row.time, row])).values()].sort((a,b) => a.time-b.time) : projectedBars;
  const display = limit && limit > 0 ? aggregated.slice(-limit) : aggregated;
  const indicators = minuteDisplayIndicators(official, display, span);
  return { official, display, indicators };
}

/** Index-align official indicator values without treating display rows as input. */
export function minuteDisplayIndicators(official: DeskCandle[], display: DeskCandle[], span: number): DeskIndicators {
  const computed = buildDeskIndicatorsWithGaps(official, span);
  const officialIndex = new Map(official.map((row, index) => [row.time, index]));
  const indicators = Object.fromEntries(Object.entries(computed).map(([key, values]) => [
    key, display.map(row => {
      const index = officialIndex.get(row.time);
      return index == null ? null : values[index];
    }),
  ])) as DeskIndicators;
  return indicators;
}
