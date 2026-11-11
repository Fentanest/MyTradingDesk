import type { AuthorityResult, SessionAuthority } from "@/lib/api/session-authority";
import type { DeskLiveQuoteSnapshot } from "./types";
import type { LsTickFrame } from "./stream";
import { usCurrentQuoteAxis, usQuoteSampleCurrent } from "./us-watchlist";

/** Order input only. Display snapshots and receive-time rejected authority never
 * become an order price, even if a later render's wall clock catches up. */
export function deskOrderEventPrice({
  requiresSessionAuthority, orderAuthority, displayAuthority: authority, nowMono, session,
  selectedQuote, quoteStreamFresh, polledQuote,
}: {
  requiresSessionAuthority: boolean;
  orderAuthority: AuthorityResult;
  displayAuthority?: Readonly<SessionAuthority>;
  nowMono: number;
  session: string;
  selectedQuote: DeskLiveQuoteSnapshot | null;
  quoteStreamFresh: boolean;
  polledQuote?: { price: number | null; quoteFrame?: LsTickFrame; quoteDisplayOnly?: boolean };
}): number | null {
  if (requiresSessionAuthority && (orderAuthority.state !== "available" ||
      !Number.isFinite(nowMono) || nowMono >= orderAuthority.expiresMono)) return null;
  if (selectedQuote && selectedQuote.ts > 0 && quoteStreamFresh &&
      (!requiresSessionAuthority || usQuoteSampleCurrent(selectedQuote, session, authority))) {
    return selectedQuote.price;
  }
  if (!requiresSessionAuthority || polledQuote?.quoteFrame && usCurrentQuoteAxis(polledQuote.quoteFrame, session, authority)) {
    return polledQuote?.quoteDisplayOnly ? null : polledQuote?.price ?? null;
  }
  return null;
}
