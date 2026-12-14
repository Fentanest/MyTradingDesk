import type { WatchBotJobFormStateValues } from "@/components/board/watch-bot/useWatchBotJobFormState";

/** Verified watch-bot integration support, supplied by the execution server. */
export interface WatchBotExecutionCapabilities {
  /** Missing fields from an older server never enable a protection option. */
  broker_stop?: boolean;
  bracket_oco?: boolean;
  scheduled_order?: boolean;
  slicing: boolean;
  cancel: boolean;
  venue_candidates: Array<"KRX" | "NXT">;
}

export type WatchBotExecutionFormValues = Pick<WatchBotJobFormStateValues,
  "useBrokerStop" | "brokerStopSlippagePct" | "brokerStopTrailingRatchet" | "slicingMode" | "limitTimeoutSeconds" | "partialFillPolicy" | "maxCancelReplace" |
  "venueRouting" | "fixedVenue" | "fallbackVenue" | "krxFeeBps" | "nxtFeeBps"
>;

/** One normalization for both the editor and the values passed to save. */
export function normalizeWatchBotExecutionForm(
  values: WatchBotExecutionFormValues,
  capabilities: WatchBotExecutionCapabilities,
): WatchBotExecutionFormValues {
  const next: WatchBotExecutionFormValues = {
    useBrokerStop: capabilities.broker_stop === true && values.useBrokerStop,
    brokerStopSlippagePct: capabilities.broker_stop === true && values.useBrokerStop ? values.brokerStopSlippagePct : null,
    brokerStopTrailingRatchet: capabilities.broker_stop === true && values.useBrokerStop && values.brokerStopTrailingRatchet,
    slicingMode: values.slicingMode,
    limitTimeoutSeconds: values.limitTimeoutSeconds,
    partialFillPolicy: values.partialFillPolicy,
    maxCancelReplace: values.maxCancelReplace,
    venueRouting: values.venueRouting,
    fixedVenue: values.fixedVenue,
    fallbackVenue: values.fallbackVenue,
    krxFeeBps: values.krxFeeBps,
    nxtFeeBps: values.nxtFeeBps,
  };
  if (!capabilities.slicing) next.slicingMode = "";
  if (!capabilities.cancel) {
    next.limitTimeoutSeconds = 0;
    next.partialFillPolicy = "cancel_remaining";
    next.maxCancelReplace = 0;
  }
  const venues = capabilities.venue_candidates;
  if (!venues.length || (next.venueRouting === "best_explicit" && venues.length < 2)) {
    next.venueRouting = "selected_session";
  }
  if (!next.fixedVenue || !venues.includes(next.fixedVenue)) next.fixedVenue = "";
  if (!next.fallbackVenue || !venues.includes(next.fallbackVenue)) next.fallbackVenue = "";
  if (!venues.includes("KRX")) next.krxFeeBps = null;
  if (!venues.includes("NXT")) next.nxtFeeBps = null;
  return next;
}
