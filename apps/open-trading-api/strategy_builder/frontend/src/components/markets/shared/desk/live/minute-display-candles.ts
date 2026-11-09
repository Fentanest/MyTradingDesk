import type { MinuteDisplayObservation } from "@/lib/api/chart-observation";
import type { DeskCandle, DeskIndicators } from "../types";
import { buildDeskIndicatorsWithGaps } from "./indicators";

export type MinuteDisplayArrays = {
  official: DeskCandle[];
  display: DeskCandle[];
  indicators: DeskIndicators;
  hasGaps: boolean;
};

export function minuteEstimateTooltip(row: Pick<DeskCandle, "estimate" | "estimatedMinuteCount"> | undefined): string | null {
  if (row?.estimate === "no_trade_display") return "무거래 · 표시용 분봉 · 지표에서 제외";
  if (row?.estimate === "contains_estimated_minutes") {
    return `표시용 분봉 포함 ${row.estimatedMinuteCount ?? 0}분 · 실거래 기준`;
  }
  return null;
}

const MINUTE = 60;

/** Mirrors the server's minute_aggregation_grid_exact guard. */
export function minuteDisplayGridExact(minutes: number): boolean {
  return Number.isSafeInteger(minutes) && minutes > 0 && 60 % minutes === 0;
}

/** UC-5 display projection. Market-common: only a complete API session can supply empty slots. */
export function minuteDisplayArrays(
  realMinutes: readonly DeskCandle[],
  observation: MinuteDisplayObservation | null | undefined,
  minutes: number,
  officialRows?: readonly DeskCandle[],
  limit?: number,
): MinuteDisplayArrays {
  const span = minutes * MINUTE;
  if (!minuteDisplayGridExact(minutes)) {
    throw new Error("invalid minute interval");
  }
  const real = [...realMinutes].sort((a, b) => a.time - b.time);
  const byTime = new Map(real.map(row => [row.time, row]));
  const projected: DeskCandle[] = [];
  const eligibleReal = new Set<number>();
  let hasGaps = !observation || observation.sessions.length === 0;
  if (observation) for (const session of observation.sessions) {
    if (!session.complete || !session.pagination_complete || !session.session_start_reached ||
        !session.supply_policy_clear || !session.parsing_ok || session.first_trade_ts == null) { hasGaps = true; continue; }
    const end = Math.min(session.window_end, session.api_authority_before, observation.api_authority_before);
    const first = session.first_trade_ts;
    if (!Number.isSafeInteger(first) || first % MINUTE !== 0 || first < session.window_start ||
        first >= end || end - first > 24 * 60 * MINUTE) { hasGaps = true; continue; }
    const firstRow = byTime.get(first);
    if (!firstRow || firstRow.close <= 0 || firstRow.attribution !== "confirmed" ||
        (firstRow.displaySession ?? firstRow.marketSession) !== session.session ||
        firstRow.tradingDate !== session.trading_date) { hasGaps = true; continue; }
    eligibleReal.add(first);
    let close = firstRow.close;
    for (let ts = first + MINUTE; ts < end; ts += MINUTE) {
      const row = byTime.get(ts);
      if (row) {
        if (row.attribution !== "confirmed" || (row.displaySession ?? row.marketSession) !== session.session ||
            row.tradingDate !== session.trading_date || row.close <= 0) { hasGaps = true; break; }
        eligibleReal.add(ts);
        close = row.close;
      } else {
        projected.push({
          time: ts, open: close, high: close, low: close, close, volume: 0,
          tradingDate: session.trading_date, marketSession: firstRow.marketSession,
          displaySession: firstRow.displaySession,
          attribution: "confirmed", estimate: "no_trade_display",
        });
      }
    }
  }
  const displayMinutes = [...(officialRows ? real.filter(row => eligibleReal.has(row.time)) : real), ...projected].sort((a, b) => a.time - b.time);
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
      const trades = bucket.filter(row => row.estimate !== "no_trade_display");
      const contributing = trades.length ? trades : bucket;
      const first = contributing[0];
      const last = contributing[contributing.length - 1];
      const estimatedCount = bucket.length - trades.length;
      // Display-only estimates have no evidentiary weight. A real minute with
      // weaker evidence must still break indicator windows for the whole N bar.
      const weak = trades.find(row => row.evidenceState === "conflict") ??
        trades.find(row => row.evidenceState === "unavailable" || row.evidenceState === "no_trade") ??
        trades.find(row => row.evidenceState === "forming") ??
        trades.find(row => row.evidenceState !== "final");
      const unconfirmed = trades.find(row => row.attribution !== "confirmed");
      const sameSession = trades.every(row => row.marketSession === first.marketSession && row.displaySession === first.displaySession && row.tradingDate === first.tradingDate);
      return {
        ...first, time, open: first.open, high: Math.max(...contributing.map(row => row.high)),
        low: Math.min(...contributing.map(row => row.low)), close: last.close,
        volume: trades.reduce((total, row) => total + row.volume, 0),
        attribution: unconfirmed || !sameSession ? "unconfirmed" : first.attribution,
        attributionReason: unconfirmed?.attributionReason ?? (!sameSession ? "mixed_session_bucket" : first.attributionReason),
        evidenceState: weak ? weak.evidenceState ?? "unavailable" : first.evidenceState,
        evidenceReason: weak?.evidenceReason ?? first.evidenceReason,
        finality: trades.some(row => row.finality !== "final") ? "forming" : first.finality,
        marketSession: sameSession ? first.marketSession : null,
        tradingDate: sameSession ? first.tradingDate : undefined,
        ...(display && estimatedCount ? {
          estimate: trades.length ? "contains_estimated_minutes" as const : "no_trade_display" as const,
          estimatedMinuteCount: estimatedCount,
        } : {}),
      };
    });
  };
  const official = officialRows ? [...officialRows] : aggregate(real, false);
  const projectedBars = aggregate(displayMinutes, true);
  const aggregated = officialRows ? [...new Map([...officialRows, ...projectedBars].map(row => [row.time, row])).values()].sort((a,b) => a.time-b.time) : projectedBars;
  const display = limit && limit > 0 ? aggregated.slice(-limit) : aggregated;
  const indicators = minuteDisplayIndicators(official, display, span);
  return { official, display, indicators, hasGaps };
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
