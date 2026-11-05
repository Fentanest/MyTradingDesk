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

export { periodicOutcome, type PeriodicOutcome } from "@/lib/api/chart-series-state";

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
