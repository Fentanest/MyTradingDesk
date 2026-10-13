import type { DeskLiveOverlay, DeskMarketRules } from "./types";

/** Only session-owned overlay fields are cleared; the input is never mutated. */
export function resetOverlayForSessionChange(
  prev: DeskLiveOverlay,
  rules: DeskMarketRules,
): DeskLiveOverlay {
  return rules.resetOverlayOnSessionChange(prev);
}
