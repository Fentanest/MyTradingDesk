import type { PeriodicCheck } from "./periodic-check";

/** One transition for decoded chart views. Scope/authority/expiry remain input;
 * a failed empty fetch cannot masquerade as an empty successful series. */
export function chartViewState(input: {
  count: number;
  hasDisplayedCandles?: boolean;
  failure?: string | null;
  retain?: boolean;
  notes?: readonly (string | null | undefined)[];
  emptyNotes?: readonly (string | null | undefined)[];
}) {
  if (input.retain && input.hasDisplayedCandles !== false) return { retainOverlay: true, partialNote: input.notes?.filter(Boolean).join(" · ") || undefined };
  if (input.failure) throw new Error(input.failure);
  return { retainOverlay: false, partialNote: [
    ...(input.notes ?? []), ...(!input.count ? input.emptyNotes ?? [] : []),
  ].filter(Boolean).join(" · ") || undefined };
}

/** Decoded source facts enter one acceptance/empty/retain/projection pipeline.
 * Received normal rows survive a failed refresh. Completion evidence describes
 * the display observation only, never persistence completeness. */
export type ChartAcquisitionFacts = {
  hasDisplayedCandles?: boolean;
  error?: string | null;
  liveError?: string | null;
  liveLegOutcome?: string | null;
  emptyKind?: string | null;
  incomplete?: boolean;
  retain?: boolean;
  failureLabel?: string;
  notes?: readonly (string | null | undefined)[];
  emptyNotes?: readonly (string | null | undefined)[];
};

export function chartSeriesFailed(input: ChartAcquisitionFacts & {count: number}): boolean {
  return !!( input.error || input.liveError || input.liveLegOutcome === "error" || input.incomplete ||
    ["fetch_failed", "query_failed"].includes(input.emptyKind ?? "") ||
    (!input.count && input.emptyKind === "cache_unavailable"));
}

export function chartSeriesState(input: ChartAcquisitionFacts & {count: number}) {
  const failed = chartSeriesFailed(input);
  const failure = input.failureLabel ?? "차트 조회 실패";
  const retaining = input.retain && input.hasDisplayedCandles !== false;
  return chartViewState({ ...input, failure: failed && !input.count ? failure : undefined,
    notes: failed && input.count && !retaining && !input.notes?.some(Boolean) ? [failure] : input.notes });
}

export type PeriodicOutcome = { retain: boolean; note: string };

/**
 * What a periodic response means for the display. Nothing confirmed (budget,
 * provider error, continuation left before the prior boundary) keeps the
 * displayed series and its boundary untouched; `applied` and a full
 * re-completion carry a new observation.
 */
export function periodicOutcome(
  check: PeriodicCheck | null | undefined,
  validation: "reconnect" | "session_transition" | "periodic" | undefined,
  formingReason?: string | null,
  requiresCheck = false,
): PeriodicOutcome {
  if (validation !== "periodic") return { retain: false, note: "" };
  // D has no desk_chart envelope. Its F response carries the provider walk
  // outcome; a failed walk must not erase the last observed display value.
  if (!check) {
    if (requiresCheck) return { retain: true, note: "차트 갱신 실패 · 이전 시세" };
    if (formingReason && [
      "chart_validation_budget_exhausted", "api_error", "pagination_incomplete",
      "parsing_failed", "session_start_not_reached",
    ].includes(formingReason)) return { retain: true, note: formingReason === "chart_validation_budget_exhausted" ? "" : "차트 갱신 실패 · 이전 시세" };
    return { retain: false, note: "" };
  }
  switch (check.state) {
    case "applied": {
      return {
        retain: false,
        note: "",
      };
    }
    case "full_recompletion":
      return { retain: false, note: "" };
    case "skipped":
      return { retain: true, note: "" };
    case "prefix_not_connected":
      return {
        retain: true,
        note: "차트 갱신 지연 · 이전 시세",
      };
    default:
      return { retain: true, note: "차트 갱신 실패 · 이전 시세" };
  }
}


/** One reason vocabulary for minute/period charts in both market adapters. */
export function transientChartReason(reason?: string | null): boolean {
  return /^(provider_query_failed|history_consumer_expired|provider_response_invalid)(?:[: ]|$)/.test(reason ?? "");
}
export function chartPartialNotice(reason?: string | null): string {
  if (!transientChartReason(reason)) return "";
  const cause = reason?.includes("IGW00201") ? "공급자 요청 제한"
    : reason?.startsWith("history_consumer_expired") ? "응답 지연"
    : reason?.startsWith("provider_response_invalid") ? "시세 응답 오류" : "공급자 조회 실패";
  return `일부만 받음 · ${cause} · 다시 조회`;
}
export function chartTruncationNotice(truncated: boolean, reason?: string | null): string {
  if (!truncated) return "";
  return chartPartialNotice(reason) || (reason === "ls_page_cap" ? "앞 구간 일부 · 조회 범위 상한" : "앞 구간 일부");
}
