import { normalizeDomesticStockCode } from "@/lib/domestic-stock-code";
import type { DeskLevel, DeskOrderbookMeta } from "../types";
import type { DeskLiveBookSnapshot, DeskLiveOverlay } from "./types";

export function orderbookScope(market: "kr" | "us", session: string, code: string): string {
  const symbol = market === "kr" ? normalizeDomesticStockCode(code) : code.trim().toUpperCase();
  return `${market}:${session === "pre" ? "premarket" : session}:${symbol}`;
}

/** Source local clock, not browser today. GSH's normalized date already belongs to loctime. */
export function orderbookClock(book: { date?: string; hotime?: string; tz?: string }, market: "kr" | "us", quotedAt?: string | null): string | null {
  const zone = market === "kr" ? "Asia/Seoul" : "America/New_York";
  if (quotedAt && Number.isFinite(Date.parse(quotedAt))) {
    const parts = new Intl.DateTimeFormat("en-CA", { timeZone: zone, year: "numeric", month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", second: "2-digit", hourCycle: "h23" }).formatToParts(new Date(quotedAt));
    return zone + ":" + ["year", "month", "day", "hour", "minute", "second"].map(key => parts.find(part => part.type === key)?.value ?? "").join("");
  }
  const date = (book.date ?? "").replaceAll("-", ""), clock = (book.hotime ?? "").replaceAll(":", "");
  if (book.tz && book.tz !== zone || !/^\d{8}$/.test(date) || !/^([01]\d|2[0-3])[0-5]\d[0-5]\d$/.test(clock)) return null;
  const iso = `${date.slice(0,4)}-${date.slice(4,6)}-${date.slice(6)}`;
  const at = Date.parse(iso + "T00:00:00Z");
  if (!Number.isFinite(at) || new Date(at).toISOString().slice(0,10) !== iso) return null;
  return `${zone}:${date}${clock}`;
}

export type BookObservation = {
  asks: DeskLevel[]; bids: DeskLevel[]; clock?: string | null; sourceReceivedAt?: number;
  totalAsk?: number; totalBid?: number; receivedAt: number; requestedAt?: number; meta?: DeskOrderbookMeta;
};
export type OrderbookEvidence = { scope: string; missed: BookObservation | null };
function sameBook(a: BookObservation, b: BookObservation): boolean {
  const side = (x: DeskLevel[], y: DeskLevel[]) => x.length === y.length && x.every((row, i) => row.px === y[i].px && row.qty === y[i].qty);
  const total = (x?: number, y?: number) => x == null || y == null || x === y;
  return side(a.asks,b.asks) && side(a.bids,b.bids) && total(a.totalAsk,b.totalAsk) && total(a.totalBid,b.totalBid);
}
function clockOrder(a: BookObservation, b: BookObservation): number | null {
  if (!a.clock || !b.clock || a.clock.split(":").slice(0,-1).join(":") !== b.clock.split(":").slice(0,-1).join(":")) return null;
  return a.clock === b.clock ? 0 : a.clock > b.clock ? 1 : -1;
}
/** true is evidence of a newer missed version; null means insufficient ordering evidence. */
function newerPoll(poll: BookObservation, stream: BookObservation): boolean | null {
  if (sameBook(poll,stream)) return false;
  const clock = clockOrder(poll,stream);
  if (clock != null && clock !== 0) return clock > 0;
  // A later native delivery recovers an equal-clock revision (or missing source clock).
  if (stream.receivedAt >= poll.receivedAt) return false;
  const requestAfter = poll.requestedAt != null && poll.requestedAt >= stream.receivedAt;
  if (poll.requestedAt != null && !requestAfter) return false;
  // Equal/missing source clocks: an older producer observation is not a new revision.
  const a = poll.sourceReceivedAt, b = stream.sourceReceivedAt;
  const receipts = a != null && b != null && a > 0 && b > 0;
  if (requestAfter && receipts && a !== b) return a > b;
  if (requestAfter && (clock === 0 || receipts)) return true;
  return null;
}
function laterEvidence(a: BookObservation, b: BookObservation | null): BookObservation {
  if (!b) return a;
  const clock = clockOrder(a,b);
  if (clock != null && clock !== 0) return clock > 0 ? a : b;
  return a.receivedAt > b.receivedAt ? a : b;
}
export function reconcileOrderbookEvidence(
  inputStream: DeskLiveBookSnapshot | null,
  polled: Pick<DeskLiveOverlay,"asks"|"bids"|"orderbookMeta">,
  connection: { pipeAlive: boolean; hasFrame?: boolean; scopeKey?: string },
  previous?: OrderbookEvidence | null,
) {
  const scope = connection.scopeKey ?? polled.orderbookMeta?.scopeKey ?? inputStream?.scopeKey ?? "";
  let stream = inputStream && (!connection.scopeKey || inputStream.scopeKey === scope) ? inputStream : null;
  const validPoll = !connection.scopeKey || polled.orderbookMeta?.origin === "sample" || polled.orderbookMeta?.scopeKey === scope;
  const meta = validPoll ? polled.orderbookMeta : undefined;
  const raw = meta?.streamEvidence;
  if (raw && (!connection.scopeKey || raw.scopeKey === scope) && (!stream || raw.receivedAt > stream.receivedAt)) stream = raw;
  const poll: BookObservation | null = meta && polled.asks && polled.bids ? {
    asks: polled.asks, bids: polled.bids, clock: meta.clockKey, sourceReceivedAt: meta.ts,
    totalAsk: meta.totalAsk, totalBid: meta.totalBid, receivedAt: meta.receivedAt ?? -Infinity,
    requestedAt: meta.requestedAt, meta,
  } : null;
  const native: BookObservation | null = stream ? { ...stream, clock: stream.clockKey, sourceReceivedAt: stream.ts } : null;
  let missed = previous?.scope === scope ? previous.missed : null;
  if (missed && native && newerPoll(missed,native) === false) missed = null;
  const compared = native && poll ? newerPoll(poll,native) : false;
  if (native && poll && compared === true) missed = laterEvidence(poll,missed);
  const evidence = previous?.scope === scope && previous.missed === missed ? previous : { scope, missed };
  const hasFrame = connection.hasFrame ?? Boolean(native);
  const state: "live" | "stalled" | "fallback" = !connection.pipeAlive || !native || !hasFrame ? "fallback" : missed ? "stalled" : compared === null ? "fallback" : "live";
  // A regressing cache cannot erase an already observed missed version.
  let chosen = missed;
  if (!chosen) {
    if (!native) chosen = poll;
    else if (!poll) chosen = native;
    else {
      const order = clockOrder(poll,native);
      const showPoll = order != null && order !== 0 ? order > 0
        : sameBook(poll,native) ? (!native.clock && Boolean(poll.clock) || !connection.pipeAlive && poll.receivedAt > native.receivedAt)
          : !connection.pipeAlive ? poll.receivedAt > native.receivedAt : compared !== false;
      chosen = showPoll ? poll : native;
    }
  }
  return { stream, chosen, evidence, state, useStream: Boolean(stream && chosen === native), meta };
}
