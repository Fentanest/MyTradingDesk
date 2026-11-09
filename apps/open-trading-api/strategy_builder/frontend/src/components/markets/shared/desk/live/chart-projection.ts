import { chartSeriesState, chartViewState, type ChartAcquisitionFacts } from "@/lib/api/chart-series-state";
export { chartSeriesState, chartViewState } from "@/lib/api/chart-series-state";
import type { MinuteDisplayObservation } from "@/lib/api/chart-observation";
import type { DeskCandle } from "../types";
import type { DeskCandleAuthority, DeskDomainPatch, DeskLiveOverlay } from "./types";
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
export function projectChartIndicators(official: DeskCandle[], display: DeskCandle[], minutes?: number | null, ready = true) {
  if (!ready) return minuteDisplayIndicators([], display, (minutes ?? 1) * 60);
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

export function toDeskSeries<T extends ChartSeriesFacts>(
  rows: DeskCandle[], facts: T,
  empty?: { confirmed: boolean; fallback: ChartSeriesFacts },
) {
  const candles = normalizeChartCandles(rows);
  // Empty confirmation belongs to the source adapter. The selection itself
  // is the same for every market and never promotes the last historical row.
  const accepted = candles.length > 0 || empty == null || empty.confirmed;
  const authority = accepted ? facts : empty!.fallback;
  return { candles, accepted, authority: { ...facts, ...normalizeCandleAuthority(authority) } };
}

/** Build state only after wire/authority validation. Optional overlay fields are
 * explicit inputs so a refresh keeps the existing clear-versus-retain contract. */
export function buildChartSeriesPatch(
  series: {
    candles: DeskCandle[];
    authority?: DeskCandleAuthority;
    evidence?: DeskLiveOverlay["candleEvidence"];
    persistenceCoverage?: DeskLiveOverlay["persistenceCoverage"];
  },
  input: {
    axis: DeskLiveOverlay["candleAxis"];
    liveBarPolicy: DeskLiveOverlay["liveBarPolicy"];
    indicators?: DeskLiveOverlay["indicators"];
    overlay?: DeskLiveOverlay;
    partialNote?: string;
    retainOverlay?: boolean;
  },
): DeskDomainPatch {
  const state = chartViewState({ count: series.candles.length, retain: input.retainOverlay, notes: [input.partialNote] });
  if (state.retainOverlay) return { overlay: {}, ...state };
  return {
    ...(input.retainOverlay == null ? {} : { retainOverlay: input.retainOverlay }),
    overlay: {
      ...input.overlay,
      candles: series.candles,
      indicators: series.authority?.acquisition && series.authority.acquisition.state !== "finished"
        ? projectChartIndicators([], series.candles, 1, false) : input.indicators ?? buildDeskIndicators(series.candles),
      candleAxis: input.axis,
      candleAuthority: series.authority,
      candleEvidence: series.evidence ?? null,
      persistenceCoverage: series.persistenceCoverage ?? null,
      liveBarPolicy: input.liveBarPolicy,
    },
    partialNote: input.partialNote,
  };
}

/** Normalized rows have one official/display split, for initial and older pages.
 * No market switch belongs after decoding; estimates stay out of indicators. */
export function projectChartView(input: {
  rows: DeskCandle[];
  minutes?: number | null;
  observation?: MinuteDisplayObservation | null;
  officialRows?: DeskCandle[];
  limit?: number;
}) {
  if (input.minutes != null) return projectMinuteDisplay({ ...input, minutes: input.minutes });
  const rows = normalizeChartCandles(input.rows);
  return { official: rows, display: rows, indicators: projectChartIndicators(rows, rows), hasGaps: false };
}

export function projectChartSeries<T extends ChartSeriesFacts = ChartSeriesFacts>(input: Parameters<typeof projectChartView>[0] & ChartAcquisitionFacts & {
  facts?: T;
  empty?: { confirmed: boolean; fallback: ChartSeriesFacts };
}) {
  const count = normalizeChartCandles(input.rows).length;
  const state = chartSeriesState({...input, count});
  const view = projectChartView(state.retainOverlay ? { rows: [], minutes: input.minutes } : input);
  const series = toDeskSeries(view.display, input.facts ?? {} as T, input.empty ?? {
    confirmed: input.observation != null || input.emptyKind === "axis_empty",
    fallback: {state: "missing_retryable"},
  });
  return { ...view, ...series, ...state };
}

/** Partial rows never enter UC-5, official indicators or live accumulation. */
export function partialMinutePatch(acquisition: import("@/lib/api/chart-observation").MinuteAcquisition,
  minutes: number, axis: DeskLiveOverlay["candleAxis"], sessionKey: (time: number) => string | null): DeskDomainPatch {
  const rows = minutes === 1 ? normalizeChartCandles(acquisition.display_rows.map(({ts,...row}) => ({time:ts,...row}))) : [];
  const timeSlots: {time:number}[] = [];
  for (let i = 1; i < rows.length; i++) {
    const first = rows[i-1].time, last = rows[i].time, key = sessionKey(first);
    if (!key || sessionKey(last) !== key || last-first > 86400) continue;
    const gap: {time:number}[] = [];
    for (let time = first+60; time < last; time += 60) {
      if (sessionKey(time) !== key) { gap.length = 0; break; }
      gap.push({time});
    }
    timeSlots.push(...gap);
  }
  return buildChartSeriesPatch({candles:rows, authority:{...normalizeCandleAuthority({}), acquisition, timeSlots}}, {
    axis, liveBarPolicy:"off", indicators:projectChartIndicators([],rows,minutes),
    overlay:{officialCandles:[], deskChart:null, sessionFormingBar:null}, partialNote:"불러오는 중 · 지표 계산 중",
  });
}
