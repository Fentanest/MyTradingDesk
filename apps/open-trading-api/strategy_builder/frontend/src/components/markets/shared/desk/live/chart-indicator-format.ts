import type { MarketId } from "../types";

/**
 * Chart hover tooltip indicator formatting. KR won indicators are rounded to
 * whole won (moving averages / Bollinger bands are computed as fractions);
 * US dollar indicators keep the presentation's existing 2-decimal format.
 */
export function formatChartIndicatorPrice(
  value: number,
  market: MarketId,
  price: (value: number) => string,
): string {
  return market === "kr" ? price(Math.round(value)) : price(value);
}
