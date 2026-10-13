import type { OverseasDeskChart } from "@/lib/api/overseas-market";
import type { DeskCandle } from "../types";
import type { DeskLiveSample } from "./forming-render";

/** First-request-minute split: never merge the same API minute with socket OHLCV. */
export function socketTail(chart: OverseasDeskChart, symbol: string, timeframe: string, held: DeskCandle | null, sample: DeskLiveSample, base?: DeskCandle): DeskCandle | null {
  const observation = chart.apiObservation;
  const ts = sample.tradeTs;
  const match = /^(\d+)m$/.exec(timeframe);
  const minutes = match ? Number(match[1]) : 0;
  if (!observation || !Number.isSafeInteger(minutes) || minutes < 1 || 60 % minutes !== 0 ||
      chart.symbol !== symbol || sample.code !== symbol ||
      sample.requestGeneration !== chart.requestGeneration || ts == null || !Number.isSafeInteger(ts) ||
      ts < observation.api_authority_before || !Number.isFinite(sample.price) || sample.price <= 0 ||
      chart.authority.state !== "open") return null;
  const window = chart.windows?.find(w => w.sessionStartTs <= ts && ts < w.endTs && w.session === sample.axis);
  if (!window || !sample.priceBasis || sample.priceBasis !== "raw") return null;
  const span = minutes * 60;
  const minute = Math.floor(ts / span) * span;
  // Only our socket-only value can seed another socket update. A new API
  // generation discards held values, including frames buffered before repair.
  const previous = held?.origin === "socket_partial" && held.socketGeneration === observation.request_generation && held.time === minute ? held : null;
  if (held?.origin === "socket_partial" && held.socketGeneration === observation.request_generation && held.time > minute) return null;
  const fingerprint = `${ts}:${sample.price}:${sample.tradeVolume ?? 0}:${sample.accVolume ?? ""}`;
  if (previous?.socketLastEvent === fingerprint || (previous?.socketLastTradeTs != null && ts < previous.socketLastTradeTs)) return null;
  // An N bar may contain API minutes before the authority boundary. Its
  // official base excludes later receipt minutes (toDeskCandles). A 1m bar
  // has no earlier minute in its bucket and remains socket-only.
  const seed = previous ?? (minutes > 1 && base?.time === minute ? base : null);
  const volume = Math.max(0, sample.tradeVolume ?? 0);
  return {
    time: minute, open: seed?.open ?? sample.price,
    high: Math.max(seed?.high ?? sample.price, sample.price),
    low: Math.min(seed?.low ?? sample.price, sample.price), close: sample.price,
    volume: (seed?.volume ?? 0) + volume, origin: "socket_partial", captureCoverage: "partial", finality: "forming",
    tradingDate: seed?.tradingDate === window.tradingDate || !seed ? window.tradingDate : undefined,
    marketSession: seed && seed.marketSession !== window.session ? null : window.session,
    attribution: seed && (seed.attribution !== "confirmed" || seed.marketSession !== window.session || seed.tradingDate !== window.tradingDate) ? "unconfirmed" : "confirmed",
    attributionReason: seed?.attributionReason,
    evidenceState: seed?.evidenceState && seed.evidenceState !== "final" && seed.evidenceState !== "forming" ? seed.evidenceState : "forming",
    evidenceReason: seed?.evidenceReason,
    socketGeneration: observation.request_generation, socketLastEvent: fingerprint, socketLastTradeTs: ts,
  };
}
