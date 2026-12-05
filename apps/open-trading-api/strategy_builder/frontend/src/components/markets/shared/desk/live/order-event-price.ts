import type { AuthorityResult, SessionAuthority } from "@/lib/api/session-authority";
import type { DeskLiveQuoteSnapshot } from "./types";
import type { LsTickFrame } from "./stream";
import { usCurrentQuoteAxis, usQuoteSampleCurrent } from "./us-watchlist";

/** Only the US price path is bound to the server session confirmation lifetime.
 * KR order price/display never were before L7-E2 and must stay that way: the
 * session authority is a badge/state input, not an order-price gate, and the
 * final order decision stays with OrderAuthority/capability (and the server).
 */
export function sessionAuthorityGatesPrice(
  market: "kr" | "us",
  requiresSessionAuthority: boolean,
): boolean {
  return market === "us" && requiresSessionAuthority;
}

/** Order input only. Display snapshots and receive-time rejected authority never
 * become a US order price, even if a later render's wall clock catches up. KR
 * keeps its pre-E2 price behavior and its venue-axis samples are validated by
 * the desk's KR quote matcher, not the US ET-frame contract. */
export function deskOrderEventPrice({
  market = "us", requiresSessionAuthority, orderAuthority, displayAuthority: authority, nowMono, session,
  selectedQuote, quoteStreamFresh, polledQuote,
}: {
  market?: "kr" | "us";
  requiresSessionAuthority: boolean;
  orderAuthority: AuthorityResult;
  displayAuthority?: Readonly<SessionAuthority>;
  nowMono: number;
  session: string;
  selectedQuote: DeskLiveQuoteSnapshot | null;
  quoteStreamFresh: boolean;
  polledQuote?: { price: number | null; quoteFrame?: LsTickFrame; quoteDisplayOnly?: boolean };
}): number | null {
  const authorityGate = sessionAuthorityGatesPrice(market, requiresSessionAuthority);
  if (authorityGate && (orderAuthority.state !== "available" ||
      !Number.isFinite(nowMono) || nowMono >= orderAuthority.expiresMono)) return null;
  if (selectedQuote && selectedQuote.ts > 0 && quoteStreamFresh &&
      (!authorityGate || usQuoteSampleCurrent(selectedQuote, session, authority))) {
    return selectedQuote.price;
  }
  if (!authorityGate || polledQuote?.quoteFrame && usCurrentQuoteAxis(polledQuote.quoteFrame, session, authority)) {
    return polledQuote?.quoteDisplayOnly ? null : polledQuote?.price ?? null;
  }
  return null;
}
