import type { DeskLiveOverlay, DeskLiveStatus, DeskMarketRules } from "./types";

/** Only session-owned overlay fields are cleared; the input is never mutated. */
export function resetOverlayForSessionChange(
  prev: DeskLiveOverlay,
  rules: DeskMarketRules,
): DeskLiveOverlay {
  return rules.resetOverlayOnSessionChange(prev);
}

// Fields returned by each auxiliary domain; peers belongs to the flow response.
const SESSION_DOMAIN_FIELDS = {
  technical: ["technical"],
  flow: ["flow", "peers"],
} as const;

/** Keep all-session data/status and clear only the session-owned domains. */
export function resetDomainsForSessionChange(
  overlay: DeskLiveOverlay,
  status: DeskLiveStatus,
  rules: DeskMarketRules,
): { overlay: DeskLiveOverlay; status: DeskLiveStatus } {
  const nextOverlay = resetOverlayForSessionChange(overlay, rules);
  const nextStatus = { ...status };
  for (const domain of Object.keys(SESSION_DOMAIN_FIELDS) as (keyof typeof SESSION_DOMAIN_FIELDS)[]) {
    if (!rules.sessionDomains.includes(domain)) continue;
    for (const field of SESSION_DOMAIN_FIELDS[domain]) delete nextOverlay[field];
    nextStatus[domain] = { origin: "sample" };
  }
  return { overlay: nextOverlay, status: nextStatus };
}
