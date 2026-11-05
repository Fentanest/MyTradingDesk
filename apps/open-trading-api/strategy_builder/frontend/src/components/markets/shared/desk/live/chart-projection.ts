import type { MinuteDisplayObservation } from "@/lib/api/chart-observation";
import type { DeskCandle } from "../types";
import type { DeskCandleAuthority } from "./types";
import { normalizeCandleSeries } from "./candles";
import { buildDeskIndicators } from "./indicators";
import { minuteDisplayArrays, minuteDisplayGridExact, minuteDisplayIndicators } from "./minute-display-candles";

/** Wire decoding stays in the market adapter; ordering and valid prices do not. */
export function normalizeChartCandles(rows: DeskCandle[]): DeskCandle[] {
  return normalizeCandleSeries(rows.filter(row => row.close > 0));
}

/** Estimates are display objects. Mixed buckets need their separate official row. */
export function selectIndicatorBars(rows: readonly DeskCandle[]): DeskCandle[] {
  return rows.filter(row => row.estimate == null);
}

/** Shared by initial loads, history extension and the forming renderer. */
export function projectChartIndicators(official: DeskCandle[], display: DeskCandle[], minutes?: number | null) {
  const input = selectIndicatorBars(official);
  if (minutes != null) return minuteDisplayIndicators(input, display, minutes * 60);
  return buildDeskIndicators(input);
}

/** Consume UC-5 unchanged, including its exact-grid and completion guards. */
export function projectMinuteDisplay(input: {
  rows: DeskCandle[];
  observation?: MinuteDisplayObservation | null;
  minutes: number;
  officialRows?: DeskCandle[];
  limit?: number;
}) {
  const rows = normalizeChartCandles(input.rows);
  if (minuteDisplayGridExact(input.minutes)) {
    return minuteDisplayArrays(rows, input.observation, input.minutes, input.officialRows, input.limit);
  }
  return { official: rows, display: rows,
    indicators: projectChartIndicators(rows, rows, input.minutes), hasGaps: true };
}

/** Shared authority defaults after each adapter decodes its wire field names. */
export function normalizeCandleAuthority(facts: { [K in keyof DeskCandleAuthority]?: DeskCandleAuthority[K] | null }): DeskCandleAuthority {
  return {
    ...(facts.displayComplete == null ? {} : { displayComplete: facts.displayComplete }),
    state: facts.state ?? "missing_retryable", currentBarTs: facts.currentBarTs ?? null,
    expectedBucket: facts.expectedBucket ?? "", stateAsOf: facts.stateAsOf ?? "",
    retryAt: facts.retryAt ?? "", source: facts.source ?? "", tradingDate: facts.tradingDate ?? "",
    expectedSourceAxis: facts.expectedSourceAxis ?? "", liveLegOutcome: facts.liveLegOutcome ?? "error",
    liveLegRows: facts.liveLegRows ?? 0, skippedReason: facts.skippedReason ?? "",
    providerErrorClass: facts.providerErrorClass ?? "", providerErrorMessage: facts.providerErrorMessage ?? "",
    finality: facts.finality ?? "",
  };
}

/** Normalized period-series DTO. Finality and the current-row flag are separate:
 * a provisional historical row is never promoted just because it is last. */
export type ChartSeriesFacts = { [K in keyof DeskCandleAuthority]?: DeskCandleAuthority[K] | null };

export function toDeskSeries<T extends ChartSeriesFacts>(rows: DeskCandle[], facts: T) {
  return { candles: normalizeChartCandles(rows), authority: { ...facts, ...normalizeCandleAuthority(facts) } };
}
