/**
 * 신 데스크 전용 LS 국장 시세 정규화.
 */

import type {
  LsRealtimeQuote,
  PriceData,
  SessionQuoteMarket,
} from "@/lib/api/market";
import { normalizeDomesticStockCode } from "@/lib/domestic-stock-code";

function quoteMarketFromLsQuote(
  quote: LsRealtimeQuote,
  fallbackMarket: SessionQuoteMarket,
): SessionQuoteMarket {
  if (quote.feed_mode === "krx") return "J";
  if (quote.feed_mode === "nxt") return "NX";
  if (quote.feed_mode === "unified") return "UN";
  if (quote.session === "프리장" || quote.session === "애프터장") return "NX";
  if (quote.session === "장후시간외" || quote.session === "동시호가") return "J";
  return fallbackMarket;
}

function normalizeSignedQuoteChange(quote: LsRealtimeQuote) {
  if (typeof quote.change === "number" && Number.isFinite(quote.change)) {
    if (quote.change_pct < 0 && quote.change > 0) return -quote.change;
    if (quote.change_pct > 0 && quote.change < 0) return Math.abs(quote.change);
    return quote.change;
  }
  if (quote.change_pct !== 0) {
    const previousClose = quote.price / (1 + quote.change_pct / 100);
    return Math.round(quote.price - previousClose);
  }
  return 0;
}

/** LS Redis quote를 데스크의 기존 PriceData 계약으로 옮긴다. */
export function buildLsPriceData(
  quote: LsRealtimeQuote | null | undefined,
  fallbackMarket: SessionQuoteMarket = "UN",
): { code: string; data: PriceData } | null {
  if (!quote || !quote.present || !(quote.price > 0)) return null;
  const code = normalizeDomesticStockCode(quote.code ?? "");
  if (!code) return null;
  const change = normalizeSignedQuoteChange(quote);
  return {
    code,
    data: {
      market: quoteMarketFromLsQuote(quote, fallbackMarket),
      price: quote.price,
      change,
      change_rate: quote.change_pct,
      open: quote.open,
      high: quote.high,
      low: quote.low,
      volume: quote.acc_volume,
      previous_close: quote.price - change,
      stock_code: code,
      w52_high: null,
      w52_low: null,
    },
  };
}

/** 같은 가격의 국장 REST 시세에 있는 등락률만 무비율 snapshot에 보존한다. */
export function krSnapshotDisplayRate(
  quote: { price: number; changeRate: number | null },
  listed: { price: number | null; rate: number | null } | undefined,
): number | null {
  return quote.changeRate ?? (quote.price === listed?.price ? listed.rate : null);
}
