import { chartPartialNotice, chartSeriesState, chartViewState, type ChartAcquisitionFacts } from "@/lib/api/chart-series-state";
export { chartSeriesState, chartViewState } from "@/lib/api/chart-series-state";
import type { MinuteDisplayObservation } from "@/lib/api/chart-observation";
import type { DeskCandle } from "../types";
import type { DeskCandleAuthority, DeskDomainPatch, DeskLiveOverlay } from "./types";
import { normalizeCandleSeries } from "./candles";
import { buildDeskIndicators } from "./indicators";
import { minuteDisplayArrays, minuteDisplayIndicators } from "./minute-display-candles";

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

/** Market-common minute display: received rows are official input, estimates are display only. */
export function projectMinuteDisplay(input: {
  rows: DeskCandle[];
  observation?: MinuteDisplayObservation | null;
  /** Server response time; never a browser wall-clock guess. */
  asOf?: number | null;
  minutes: number;
  officialRows?: DeskCandle[];
  limit?: number;
  /** Rows are received at the requested provider interval. */
  native?: boolean;
}) {
  if (input.native) {
    const official = normalizeChartCandles(input.rows.filter(row => row.estimate == null));
    const gaps: DeskCandle[] = [];
    const span = input.minutes * 60;
    const observation = input.observation;
    if (observation && Number.isSafeInteger(span) && span > 0) {
      for (const session of observation.sessions) {
        if (!["premarket", "regular", "after"].includes(session.session) ||
            !session.session_start_reached || !session.pagination_complete ||
            !session.supply_policy_clear || !session.parsing_ok) continue;
        const end = Math.min(session.window_end, session.api_authority_before, observation.api_authority_before,
          Number.isFinite(input.asOf) ? input.asOf! : Infinity);
        let previous: DeskCandle | undefined;
        for (const row of official) {
          if (row.time < session.window_start) continue;
          if (row.time >= end) break;
          // Anchor each candidate to received timestamps. An off-grid row
          // cannot establish a whole missing slot between itself and its neighbor.
          if (previous && (row.time - previous.time) % span === 0) {
            const close = previous.close;
            for (let time = previous.time + span; time < row.time; time += span) {
              gaps.push({
                time, open: close, high: close, low: close, close, volume: 0,
                tradingDate: session.trading_date, marketSession: previous.marketSession,
                displaySession: session.session, attribution: "confirmed", estimate: "no_trade_display",
              });
            }
          }
          previous = row;
        }
      }
    }
    const display = normalizeChartCandles([...gaps, ...official]);
    return { official, display, indicators: projectChartIndicators(official, display, input.minutes) };
  }
  return minuteDisplayArrays(normalizeChartCandles(input.rows), input.observation, input.minutes, input.officialRows, input.limit, input.asOf);
}

/** Shared authority defaults after each adapter decodes its wire field names. */
export function normalizeCandleAuthority(facts: { [K in keyof DeskCandleAuthority]?: DeskCandleAuthority[K] | null }): DeskCandleAuthority {
  return {
    state: facts.state ?? "missing_retryable", currentBarTs: facts.currentBarTs ?? null,
    expectedBucket: facts.expectedBucket ?? "", stateAsOf: facts.stateAsOf ?? "",
    retryAt: facts.retryAt ?? "", source: facts.source ?? "", tradingDate: facts.tradingDate ?? "",
    expectedSourceAxis: facts.expectedSourceAxis ?? "", liveLegOutcome: facts.liveLegOutcome ?? "error",
    liveLegRows: facts.liveLegRows ?? 0, skippedReason: facts.skippedReason ?? "",
    providerErrorClass: facts.providerErrorClass ?? "", providerErrorMessage: facts.providerErrorMessage ?? "",
    providerFailureReason: facts.providerFailureReason ?? "",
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
  const partialNote = [input.partialNote, series.candles.length ? series.authority?.providerFailureReason : undefined].filter(Boolean).join(" · ") || undefined;
  const state = chartViewState({ count: series.candles.length, retain: input.retainOverlay, notes: [partialNote] });
  if (state.retainOverlay) return { overlay: {}, ...state };
  return {
    ...(input.retainOverlay == null ? {} : { retainOverlay: input.retainOverlay }),
    overlay: {
      ...input.overlay,
      candles: series.candles,
      indicators: input.indicators ?? buildDeskIndicators(series.candles),
      candleAxis: input.axis,
      candleAuthority: series.authority,
      persistenceCoverage: series.persistenceCoverage ?? null,
      liveBarPolicy: input.liveBarPolicy,
    },
    partialNote,
  };
}

/** Normalized rows have one official/display split, for initial and older pages.
 * No market switch belongs after decoding; estimates stay out of indicators. */
export function projectChartView(input: {
  rows: DeskCandle[];
  minutes?: number | null;
  observation?: MinuteDisplayObservation | null;
  /** Server response time; never a browser wall-clock guess. */
  asOf?: number | null;
  officialRows?: DeskCandle[];
  limit?: number;
  native?: boolean;
}) {
  if (input.minutes != null) return projectMinuteDisplay({ ...input, minutes: input.minutes });
  const rows = normalizeChartCandles(input.rows);
  return { official: rows, display: rows, indicators: projectChartIndicators(rows, rows) };
}

export function projectChartSeries<T extends ChartSeriesFacts = ChartSeriesFacts>(input: Parameters<typeof projectChartView>[0] & ChartAcquisitionFacts & {
  facts?: T;
  incompleteReason?: string | null;
  empty?: { confirmed: boolean; fallback: ChartSeriesFacts };
}) {
  const count = normalizeChartCandles(input.rows).length;
  const partial = count ? chartPartialNotice(input.incompleteReason) : "";
  const facts = {...(input.facts ?? {} as T), ...(partial ? {providerFailureReason:partial, providerErrorClass:"query_failed"} : {})};
  const state = chartSeriesState({...input, count, incomplete:input.incomplete || !!partial,
    notes:partial ? [partial] : input.notes});
  const view = projectChartView(state.retainOverlay ? { rows: [], minutes: input.minutes } : input);
  const series = toDeskSeries(view.display, facts ?? {} as T, input.empty ?? {
    confirmed: input.observation != null || input.emptyKind === "axis_empty",
    fallback: {state: "missing_retryable"},
  });
  return { ...view, ...series, ...state };
}

/** Preview-only patch: rows received before any official bars exist. They never
 * become official input or live accumulation; official partial `bars` use the
 * normal projection and carry only the partial-basis marker. */
export function partialMinutePatch(acquisition: import("@/lib/api/chart-observation").MinuteAcquisition,
  minutes: number, axis: DeskLiveOverlay["candleAxis"], sessionKey: (time: number) => string | null,
  native = false): DeskDomainPatch {
  const span = minutes * 60;
  const rows = (minutes === 1 || native) && Number.isSafeInteger(span) && span > 0
    ? normalizeChartCandles(acquisition.display_rows.map(({ts,...row}) => ({time:ts,...row}))) : [];
  const timeSlots: {time:number}[] = [];
  for (let i = 1; i < rows.length; i++) {
    const first = rows[i-1].time, last = rows[i].time, key = sessionKey(first);
    if (!key || sessionKey(last) !== key || last-first > 86400 || (last-first) % span !== 0) continue;
    const gap: {time:number}[] = [];
    for (let time = first+span; time < last; time += span) {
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


/**
 * 「현재 봉이 없다」 상태의 화면 문구. 서버가 준 사실만으로 세 가지를 가른다:
 * 조회 실패(재시도 중) / 조회는 성공했으나 이번 칸 봉만 없음 / 아직 응답 사실 부족.
 * 시간이 지났다고 숨기지 않는다 — 상태가 바뀔 때까지 같은 사실을 같은 문구로 보인다.
 * 「이번 칸 무거래」는 공급자 응답으로 확정할 수 없으므로 단정하지 않는다.
 */
export function candleAuthorityBadge(authority: DeskCandleAuthority | null | undefined): { kind: "failed" | "slot-empty" | "checking"; text: string; title: string } | null {
  if (authority?.state !== "missing_retryable") return null;
  const failedClass = ["query_failed", "fetch_failed", "timeout", "provider_not_provided", "range_unavailable"].includes(authority.providerErrorClass);
  const detail = authority.providerFailureReason || authority.providerErrorMessage || "";
  if (authority.liveLegOutcome === "error" || failedClass || authority.acquisition?.state === "failed") {
    return { kind: "failed", text: "차트 조회 실패 · 다시 시도 중", title: detail || "차트 자료 조회가 실패해 현재 칸을 확인하지 못했습니다." };
  }
  if (authority.liveLegOutcome === "bars") {
    return {
      kind: "slot-empty",
      text: "이번 칸 봉 아직 없음 · 체결 수신 대기",
      title: `조회는 성공했고 이전 봉은 있으나 현재 칸(${authority.expectedBucket || "시각 미상"})의 봉이 아직 없습니다. 기준 ${authority.stateAsOf || "시각 미상"}.`,
    };
  }
  return { kind: "checking", text: "차트 데이터 다시 확인 중", title: "현재 칸의 봉을 확인하고 있습니다." };
}
