import type { DeskLiveOverlay, DeskLiveQuoteSnapshot } from './live/types';
import type { DeskTile } from './types';

/** Display-only summary; never used for a chart tick or an order price. */
export function deskSummary(
  overlay: DeskLiveOverlay, timeframe: string,
  price: (value: number) => string, quantity: (value: number) => string,
  closedQuote?: DeskLiveQuoteSnapshot | null, closed = false,
) {
  let tiles = overlay.tiles;
  if (closed) {
    const quote = closedQuote?.source === 'daily_close' ? closedQuote : null;
    tiles = [
      { label: '마지막 정규장 종가', value: quote ? price(quote.price) : '―' },
      { label: '전일 대비', value: quote?.change == null ? '―' : price(quote.change) },
      { label: '등락률', value: quote?.changeRate == null ? '―' : `${quote.changeRate.toFixed(2)}%` },
      { label: '장 마감', value: quote?.priceDate ?? '종가 미수신' },
    ];
  } else if (timeframe === 'D' && !tiles?.length && overlay.candles?.length) {
    const bar = overlay.candles.at(-1)!;
    tiles = [
      { label: '시가 · 일봉', value: price(bar.open) },
      { label: '고가 · 일봉', value: price(bar.high), tone: 'ds-up' },
      { label: '저가 · 일봉', value: price(bar.low), tone: 'ds-down' },
      { label: '거래량 · 일봉', value: quantity(bar.volume) },
    ] as DeskTile[];
  }
  const facts = overlay.stockInfo?.facts.filter(fact =>
    ['시가총액', 'PER(TTM)', 'EPS(TTM)', '52주 최고', '52주 최저'].includes(fact.label));
  return { tiles, hero: facts?.length ? { rows: facts } : overlay.hero };
}
