import { normalizeDomesticStockCode } from "@/lib/domestic-stock-code";
import { parseUsSessionCode } from "@/components/markets/shared/us-session";
import { formatRoundedKrwNumber } from "@/lib/markets/shared/desk-format";
import type { SessionAuthority } from "@/lib/api/session-authority";
import { isUsActiveSession } from "@/lib/api/session-authority";
import type { MarketId } from "../types";
import type {
  DeskLiveAxis,
  DeskLiveDomain,
  DeskLiveContext,
  DeskLiveOverlay,
  DeskLiveSession,
  DeskMarketRules,
  QuoteAxisContext,
} from "./types";

function resetCommonOverlay(overlay: DeskLiveOverlay): DeskLiveOverlay {
  const next = { ...overlay };
  delete next.asks;
  delete next.bids;
  delete next.orderbookMeta;
  delete next.auction;
  delete next.tape;
  delete next.tiles;
  delete next.displayFallbackPrice;
  if (next.watchlist) next.watchlist = next.watchlist.map((item) => ({ ...item, quoteDisplayOnly: true, quoteFrame: undefined, quoteValidatedAt: undefined }));
  delete next.hero;
  next.aftermarketSupport = null;
  return next;
}

function resetKrOverlay(overlay: DeskLiveOverlay): DeskLiveOverlay {
  const next = resetCommonOverlay(overlay);
  delete next.intraday;
  delete next.intradayHistory;
  return next;
}

function resetUsOverlay(overlay: DeskLiveOverlay): DeskLiveOverlay {
  const next = resetCommonOverlay(overlay);
  delete next.sessionFormingBar;
  return next;
}

function krExpectedAxis(session: DeskLiveSession): DeskLiveAxis | null {
  return session === "J" || session === "NX" || session === "UN" ? session : null;
}

function usExpectedAxis(session: DeskLiveSession): DeskLiveAxis | null {
  const parsed = parseUsSessionCode(session);
  return parsed && parsed !== "closed" ? parsed : null;
}

function krQuoteAxisContext(session: DeskLiveSession): QuoteAxisContext {
  return { axis: krExpectedAxis(session), state: null, tradingDate: null };
}

function usQuoteAxisContext(
  _session: DeskLiveSession,
  usAuthority?: Readonly<SessionAuthority>,
): QuoteAxisContext {
  if (usAuthority?.state === "closed") {
    return { axis: "regular", state: "closed", tradingDate: usAuthority.trading_date };
  }
  if (usAuthority?.state === "open" && isUsActiveSession(usAuthority.active_session)) {
    return { axis: usAuthority.active_session, state: "open", tradingDate: usAuthority.trading_date };
  }
  return { axis: null, state: null, tradingDate: null };
}

function krLastKnownAxis(quoteAxis: string): DeskLiveAxis | null {
  return quoteAxis === "krx" ? "J"
    : quoteAxis === "nxt" ? "NX"
      : quoteAxis === "unified" ? "UN" : null;
}

function usLastKnownAxis(quoteAxis: string): DeskLiveAxis | null {
  return quoteAxis === "daytime" || quoteAxis === "premarket" ||
    quoteAxis === "regular" || quoteAxis === "after"
    ? quoteAxis : null;
}

const sameSession = (session: DeskLiveSession) => session;
const noInitialSession = () => "";
// The KR desk owns one server authority per selected tab: J→KRX, NX→NXT,
// UN→UN. The exchange is a server session vocabulary, never a wall-clock guess.
const krAuthorityExchange: DeskMarketRules["authorityExchange"] = (_selected, _selectedExchange, session) =>
  session === "J" ? "KRX" : session === "NX" ? "NXT" : session === "UN" ? "UN" : null;
// NAS transports the common calendar only before selection. A selected symbol
// must keep its list exchange; an unknown exchange cannot use that fallback.
const usAuthorityExchange: DeskMarketRules["authorityExchange"] = (selected, selectedExchange) =>
  selected ? selectedExchange : "NAS";
const krCandleSession = (session: DeskLiveSession) => session;
const usHistorySession = () => "all";
const usCandleSession = (session: DeskLiveSession, timeframe: string) => timeframe !== "D" ? "all" : session;
const usPrice = (n: number) => n.toLocaleString("en-US", { minimumFractionDigits: 2, maximumFractionDigits: 2 });
const usQty = (n: number) => n.toLocaleString("en-US");

export const KR_RULES: DeskMarketRules = {
  initialSession: sameSession,
  authorityExchange: krAuthorityExchange,
  timeZone: "Asia/Seoul",
  expectedAxis: krExpectedAxis,
  quoteAxisContext: krQuoteAxisContext,
  lastKnownAxis: krLastKnownAxis,
  frameScope: "all",
  reopenClosedAxisOnNewDay: true,
  historySession: sameSession,
  candleSession: krCandleSession,
  resetOverlayOnSessionChange: resetKrOverlay,
  sessionDomains: ["quote", "hero", "orderbook", "intraday", "technical", "flow"],
  intradayTodayMode: true,
  tickGenerationSource: "none",
  requiresSessionAuthority: true,
  fmt: { price: formatRoundedKrwNumber, qty: formatRoundedKrwNumber },
  lastKnownCodeAccepted: (code) => {
    const symbol = code.trim().toUpperCase();
    const normalized = normalizeDomesticStockCode(code);
    return normalized !== "" && (symbol === normalized || symbol === `A${normalized}`);
  },
};

export const US_RULES: DeskMarketRules = {
  initialSession: noInitialSession,
  authorityExchange: usAuthorityExchange,
  timeZone: "America/New_York",
  expectedAxis: usExpectedAxis,
  quoteAxisContext: usQuoteAxisContext,
  lastKnownAxis: usLastKnownAxis,
  frameScope: "trading-date",
  reopenClosedAxisOnNewDay: false,
  historySession: usHistorySession,
  candleSession: usCandleSession,
  resetOverlayOnSessionChange: resetUsOverlay,
  sessionDomains: ["quote", "hero", "orderbook"],
  intradayTodayMode: false,
  tickGenerationSource: "deskChart",
  requiresSessionAuthority: true,
  fmt: { price: usPrice, qty: usQty },
  lastKnownCodeAccepted: (code) => code.trim().length > 0,
};

export function marketRulesFor(market: MarketId): DeskMarketRules {
  return market === "kr" ? KR_RULES : US_RULES;
}

/** The domain's actual data scope, independent of its provider or viewport. */
export function domainScopeSession(rules: DeskMarketRules, domain: DeskLiveDomain, context: DeskLiveContext): string {
  if (domain === "candles") return rules.candleSession(context.session, context.timeframe);
  return rules.sessionDomains.includes(domain) ? context.session : "all";
}
