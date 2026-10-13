/**
 * UC-4 — scheduling and acceptance of the focused US chart's periodic check.
 *
 * Pure functions only (no React, no timers): `useDeskLiveData` calls them so
 * the decisions are unit-tested. The previous fixed 60-second candles poll is
 * replaced by one check every T (default 3 minutes, configurable) that asks
 * the server for the g3203 tail after the displayed API authority boundary
 * (`validation=periodic`). Only the focused chart's candles domain runs it;
 * a hidden page runs nothing (the domain runner already skips hidden runs and
 * catches up once on return).
 */
import type { PeriodicCheck } from "@/lib/api/periodic-check";
import type { DeskLiveContext, DeskSessionFormingBar } from "./types";

export const US_CHART_CHECK_DEFAULT_MS = 180_000;

/** T in ms. `NEXT_PUBLIC_US_CHART_CHECK_SECONDS` (30..3600) overrides the default. */
export function usChartCheckIntervalMs(
  raw: string | undefined = process.env.NEXT_PUBLIC_US_CHART_CHECK_SECONDS,
): number {
  const seconds = Number(raw);
  return raw != null && raw.trim() !== "" && Number.isFinite(seconds) && seconds >= 30 && seconds <= 3600
    ? Math.round(seconds * 1000)
    : US_CHART_CHECK_DEFAULT_MS;
}

/** Why the candles domain is running now. */
export type ChartRunTrigger = "initial" | "interval" | "visibility" | "renew";

export type ChartRunDecision =
  | { run: false; reason: "hidden" | "in_flight" }
  | {
      run: true;
      validation?: DeskLiveContext["chartValidation"];
      formingRenew: boolean;
    };

/**
 * One candles run. A hidden page never runs (periodic checks stop with the
 * tab). A pending reconnect/session transition always wins (full
 * re-completion); interval and visibility catch-up use the periodic budget;
 * a renewal only re-issues the server's last observation (no provider call);
 * the first run is an ordinary interactive read.
 */
export function chartRunDecision(input: {
  hidden: boolean;
  inFlight: boolean;
  trigger: ChartRunTrigger;
  pending?: DeskLiveContext["chartValidation"];
  periodicEnabled: boolean;
}): ChartRunDecision {
  if (input.hidden) return { run: false, reason: "hidden" };
  if (input.inFlight) return { run: false, reason: "in_flight" };
  if (input.pending) return { run: true, validation: input.pending, formingRenew: false };
  if ((input.trigger === "interval" || input.trigger === "visibility") && input.periodicEnabled) {
    return { run: true, validation: "periodic", formingRenew: false };
  }
  if (input.trigger === "renew") return { run: true, formingRenew: true };
  return { run: true, formingRenew: false };
}

/**
 * A late HTTP response never replaces a newer API observation of the same
 * symbol (request generations are server epoch-microsecond counters).
 */
export function acceptsApiGeneration(
  last: { code: string; generation: number } | null,
  code: string,
  generation: number,
): boolean {
  return !(last?.code === code && generation < last.generation);
}

/**
 * A response is applied only to the context that requested it: a symbol or
 * session switch (or a newer run of the same domain) cancels it.
 */
export function responseStillCurrent(
  requested: { code: string; session: string; generation: number },
  current: { code: string; session: string; generation: number },
  cancelled: boolean,
): boolean {
  return !cancelled &&
    requested.generation === current.generation &&
    requested.code === current.code &&
    requested.session === current.session;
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
  validation: DeskLiveContext["chartValidation"],
  formingReason?: string | null,
  requiresCheck = false,
): PeriodicOutcome {
  if (validation !== "periodic") return { retain: false, note: "" };
  // D has no desk_chart envelope. Its F response carries the provider walk
  // outcome; a failed walk must not erase the last observed display value.
  if (!check) {
    if (requiresCheck) return { retain: true, note: "주기 점검 결과 확인 불가 · 표시·경계 유지" };
    if (formingReason && [
      "chart_validation_budget_exhausted", "api_error", "pagination_incomplete",
      "parsing_failed", "session_start_not_reached",
    ].includes(formingReason)) return { retain: true, note: `주기 점검 건너뜀(${formingReason}) · 표시·경계 유지` };
    return { retain: false, note: "" };
  }
  switch (check.state) {
    case "applied": {
      const c = check.corrected;
      const changed = c.priceMismatch + c.apiOnly + c.priorOnly;
      return {
        retain: false,
        note: changed
          ? `주기 점검 교정 · 값 ${c.priceMismatch}분 · 추가 ${c.apiOnly}분 · 제거 ${c.priorOnly}분`
          : "주기 점검 · 변화 없음",
      };
    }
    case "full_recompletion":
      return { retain: false, note: "주기 점검 · 직전 관측 없음 → 전체 재완주" };
    case "skipped":
      return { retain: true, note: "주기 점검 건너뜀 · 검증 호출 예산 초과 · 표시·경계 유지" };
    case "prefix_not_connected":
      return {
        retain: true,
        note: "주기 점검 미연결 · 연속조회가 남아 직전 검증 구간과 잇지 못함 · 표시·경계 유지",
      };
    default:
      return { retain: true, note: `주기 점검 실패(${check.reason || "unknown"}) · 표시·경계 유지` };
  }
}

/** The D own-feed today cell whose expiry asks the server to renew it. */
export function formingRenewEligible(
  forming: DeskSessionFormingBar | null | undefined,
  timeframe: string,
): boolean {
  return timeframe === "D" && !!forming && forming.connection === "ok" &&
    forming.identityKey != null &&
    (forming.state === "available" || forming.state === "supply_paused" || forming.state === "no_trade" ||
      (forming.state === "stale" && forming.reason === "authority_expired"));
}
