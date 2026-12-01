import type { OverseasDeskChart } from "@/lib/api/overseas-market";
import type { DeskCandle } from "../types";
import type { DeskLiveSample } from "./forming-render";

/** Split socket OHLCV from the minutes or native buckets owned by the API. */
export function socketTail(chart: OverseasDeskChart, symbol: string, timeframe: string, held: DeskCandle | null, sample: DeskLiveSample, base?: DeskCandle): DeskCandle | null {
  const ts = sample.tradeTs;
  const match = /^(\d+)m$/.exec(timeframe);
  const minutes = match ? Number(match[1]) : 0;
  if (!Number.isSafeInteger(minutes) || minutes < 1 ||
      chart.symbol !== symbol || sample.code !== symbol ||
      sample.requestGeneration !== chart.requestGeneration || ts == null || !Number.isSafeInteger(ts) ||
      !Number.isFinite(sample.price) || sample.price <= 0 ||
      chart.authority.state !== "open" || sample.priceBasis !== "raw") return null;

  const native = minutes === 120 || minutes === 240;
  const span = minutes * 60;
  let bucket: number;
  let generation: number;
  if (native) {
    const observation = chart.nativeBucketObservation;
    if (!observation || observation.period_minutes !== minutes || chart.state === "stale") return null;
    // g3203 has no intrabar as-of. Every bucket before this ET anchor
    // belongs exclusively to the API.
    const anchor = observation.socket_authority_from;
    if (ts < anchor) return null;
    bucket = anchor + Math.floor((ts - anchor) / span) * span;
    if (base && bucket <= base.time) return null;
    generation = observation.request_generation;
  } else {
    const observation = chart.apiObservation;
    if (!observation || 60 % minutes !== 0 || ts < observation.api_authority_before) return null;
    bucket = Math.floor(ts / span) * span;
    generation = observation.request_generation;
  }
  const window = chart.windows?.find(w => w.sessionStartTs <= ts && ts < w.endTs && w.session === sample.axis);
  if (!window) return null;
  // Only our socket-only value can seed another socket update. A new API
  // generation discards held values, including frames buffered before repair.
  const socketHeld = held?.origin === "socket_partial" && held.socketGeneration === generation ? held : null;
  if (socketHeld && socketHeld.time > bucket) return null;
  const previous = socketHeld?.time === bucket ? socketHeld : null;
  const fingerprint = `${ts}:${sample.price}:${sample.tradeVolume ?? 0}:${sample.accVolume ?? ""}`;
  if (previous?.socketLastEvent === fingerprint || (previous?.socketLastTradeTs != null && ts < previous.socketLastTradeTs)) return null;
  // An N bar may contain API minutes before the authority boundary. Its
  // official base excludes later receipt minutes (toDeskCandles). A 1m bar
  // has no earlier minute in its bucket and remains socket-only.
  const seed = previous ?? (!native && minutes > 1 && base?.time === bucket ? base : null);
  const volume = Math.max(0, sample.tradeVolume ?? 0);
  return {
    time: bucket, open: seed?.open ?? sample.price,
    high: Math.max(seed?.high ?? sample.price, sample.price),
    low: Math.min(seed?.low ?? sample.price, sample.price), close: sample.price,
    volume: (seed?.volume ?? 0) + volume, origin: "socket_partial", captureCoverage: "partial", finality: "forming",
    tradingDate: seed?.tradingDate === window.tradingDate || !seed ? window.tradingDate : undefined,
    marketSession: seed && seed.marketSession !== window.session ? null : window.session,
    attribution: seed && (seed.attribution !== "confirmed" || seed.marketSession !== window.session || seed.tradingDate !== window.tradingDate) ? "unconfirmed" : "confirmed",
    attributionReason: seed?.attributionReason,
    evidenceState: seed?.evidenceState && seed.evidenceState !== "final" && seed.evidenceState !== "forming" ? seed.evidenceState : "forming",
    evidenceReason: seed?.evidenceReason,
    socketGeneration: generation, socketLastEvent: fingerprint, socketLastTradeTs: ts,
  };
}
