import type { DeskLiveOverlay, DeskLiveQuoteSnapshot } from './live/types';
import type { DeskTile, MarketId } from './types';

/** Display-only summary; never used for a chart tick or an order price. */
export function deskSummary(
  overlay: DeskLiveOverlay, timeframe: string,
  price: (value: number) => string, quantity: (value: number) => string,
  closedQuote?: DeskLiveQuoteSnapshot | null, closed = false,
  market?: MarketId,
) {
  let tiles = overlay.tiles;
  const recorded = closedQuote;
  if (recorded && [recorded.open, recorded.high, recorded.low, recorded.volume].some(value => value != null)) {
    const zoneSuffix = market === "us" ? " ET" : market === "kr" ? " KST" : "";
    const suffix = recorded.ts === 0 ? ` · ${recorded.priceDate}${zoneSuffix}` : "";
    tiles = [
      { label: `시가${suffix}`, value: recorded.open == null ? "―" : price(recorded.open) },
      { label: `고가${suffix}`, value: recorded.high == null ? "―" : price(recorded.high), tone: "ds-up" },
      { label: `저가${suffix}`, value: recorded.low == null ? "―" : price(recorded.low), tone: "ds-down" },
      { label: `거래량${suffix}`, value: recorded.volume == null ? "―" : quantity(recorded.volume) },
    ];
  } else if (closed) {
    const quote = closedQuote;
    const detailOnly = quote?.source === 'detail_fallback';
    tiles = [
      { label: detailOnly ? '상세 조회 가격' : quote?.source === 'daily_close' ? '마지막 정규장 종가' : '마지막 가격', value: quote ? price(quote.price) : '―' },
      { label: '전일 대비', value: quote?.change == null ? '―' : price(quote.change) },
      { label: '등락률', value: quote?.changeRate == null ? '―' : `${quote.changeRate.toFixed(2)}%` },
      { label: detailOnly ? '시세 기준' : '장 마감', value: detailOnly ? '종목 상세' : quote?.priceDate ?? '종가 미수신' },
    ];
  } else if (timeframe === 'D' && !tiles?.length && overlay.candles?.length) {
    const bar = overlay.candles.at(-1)!;
    const provisional = bar.provisional === true || bar.unsettled === true;
    tiles = [
      { label: '시가 · 일봉', value: price(bar.open) },
      { label: '고가 · 일봉', value: price(bar.high), tone: 'ds-up' },
      { label: '저가 · 일봉', value: price(bar.low), tone: 'ds-down' },
      { label: provisional ? '거래량 · 일봉 (잠정)' : '거래량 · 일봉', value: quantity(bar.volume) },
    ] as DeskTile[];
  } else if (!tiles?.length && closedQuote?.source === 'detail_fallback') {
    tiles = [
      { label: '상세 조회 가격', value: price(closedQuote.price) },
      { label: '전일 대비', value: '―' },
      { label: '등락률', value: '―' },
      { label: '시세 기준', value: '종목 상세' },
    ];
  }
  const facts = overlay.stockInfo?.facts.filter(fact =>
    ['시가총액', 'PER(TTM)', 'EPS(TTM)', '52주 최고', '52주 최저'].includes(fact.label));
  return { tiles, hero: facts?.length ? { rows: facts } : overlay.hero };
}
