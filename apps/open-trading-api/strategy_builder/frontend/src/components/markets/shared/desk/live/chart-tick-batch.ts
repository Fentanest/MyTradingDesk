import { parseMinuteInterval } from "@/generated/frontend-shared/strategy/strategy-timeframes";
import type { DeskLiveQuoteFrame, DeskLiveTick } from "./types";

/** Fold a compatible batch for chart paths that accept batch OHLCV. */
function foldTick(frames: DeskLiveQuoteFrame[], timeframe: string, requestGeneration: string | null): DeskLiveTick | null {
  if (frames.length === 0) return null;
  const last = frames[frames.length - 1];
  const minutes = timeframe.endsWith("m") ? parseMinuteInterval(timeframe) : null;
  const span = minutes ? minutes * 60 : 0;
  const tickSecond = (frame: DeskLiveQuoteFrame) => frame.tradeTs ?? Math.floor(frame.ts / 1000);
  const bucket = span > 0 ? Math.floor(tickSecond(last) / span) : null;
  const compatible = frames.filter(frame =>
    frame.code === last.code && frame.axis === last.axis && frame.priceBasis === last.priceBasis &&
    (bucket == null || Math.floor(tickSecond(frame) / span) === bucket),
  );
  if (compatible.length === 0) return null;
  let batchHigh = compatible[0].price;
  let batchLow = compatible[0].price;
  let tradeVolume = 0;
  for (const frame of compatible) {
    if (frame.price > batchHigh) batchHigh = frame.price;
    if (frame.price < batchLow) batchLow = frame.price;
    tradeVolume += frame.tradeVolume > 0 ? frame.tradeVolume : 0;
  }
  return {
    code: last.code, price: last.price, batchOpen: compatible[0].price, batchHigh, batchLow, tradeVolume,
    accVolume: last.accVolume, open: last.open, ts: last.ts, axis: last.axis,
    tradeTs: last.tradeTs, priceBasis: last.priceBasis, requestGeneration,
  };
}

/** Direct minute and daily socket tails need each trade's timestamp and identity. */
export function chartTicksForBatch(
  frames: DeskLiveQuoteFrame[], timeframe: string, requestGeneration: string | null,
  individualTrades: boolean,
): DeskLiveTick[] {
  if (individualTrades && (timeframe === "D" || (timeframe.endsWith("m") && parseMinuteInterval(timeframe) !== null))) {
    return frames.flatMap(frame => {
      const tick = foldTick([frame], timeframe, requestGeneration);
      return tick ? [tick] : [];
    });
  }
  const tick = foldTick(frames, timeframe, requestGeneration);
  return tick ? [tick] : [];
}
