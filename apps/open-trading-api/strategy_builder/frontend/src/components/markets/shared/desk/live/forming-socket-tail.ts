/**
 * UC-4 ② (N-5) — socket tail of the premarket/daytime D "today" cell.
 *
 * The server's own-feed value is the API-observed prefix of the active
 * session, authoritative only for minutes before `apiAuthorityBefore` (G3:
 * the first page request minute, floored). From that minute on the socket is
 * the only authority, so live trades of the same session axis may extend the
 * DISPLAY cell: high/low widen, close follows, volume adds the socket trade
 * volume. The completion verdict is untouched — no socket frame can make an
 * unavailable cell available, and a paused prefix is never extended.
 *
 * Same minute is never counted twice: a frame before the boundary is dropped
 * (the API already counted it), a replayed frame (same fingerprint) or an
 * out-of-order frame is dropped. A new API observation removes only trades
 * before its boundary, then joins the remaining trades to its new prefix.
 *
 * Display only: never an indicator input, never stored, never a tick target
 * of the official rows.
 */
import type { DeskCandle } from "../types";
import type { DeskLiveSample } from "./forming-render";
import type { DeskSessionFormingBar } from "./types";

export type FormingTailBar = DeskCandle & {
  formingTailIdentity: string;
  formingTailKey: string;
  formingTailLastEvent: string;
  formingTailLastTradeTs: number;
  formingTailTrades: ReadonlyArray<{ ts: number; price: number; volume: number; fingerprint: string }>;
};

const upper = (value: string | null | undefined) => (value ?? "").trim().toUpperCase();

/** Session instance survives a temporary withdrawal of the API display value. */
export function formingTailIdentity(forming: DeskSessionFormingBar | null | undefined): string | null {
  if (!forming?.identityKey || !forming.session || !forming.symbol) return null;
  return `${upper(forming.symbol)}|${forming.session}|${forming.identityKey}`;
}

/** Identity of one currently paintable API observation (null = no tail). */
export function formingTailKey(forming: DeskSessionFormingBar | null | undefined): string | null {
  if (!forming || forming.state !== "available" || forming.kind !== "own_feed_aggregate" ||
      forming.connection !== "ok" || !forming.bar || forming.priceBasis !== "raw") return null;
  const boundary = forming.apiAuthorityBefore;
  if (boundary == null || !Number.isSafeInteger(boundary) || !formingTailIdentity(forming) ||
      !forming.evidenceGeneration || !forming.session) return null;
  return `${formingTailIdentity(forming)}|${forming.evidenceGeneration}|${boundary}`;
}

/** Keep the session's trades through expiry; rebase only when a value is paintable. */
export function rebaseFormingSocketTail(
  forming: DeskSessionFormingBar | null | undefined,
  held: FormingTailBar | null | undefined,
): FormingTailBar | null {
  if (!held || held.formingTailIdentity !== formingTailIdentity(forming)) return null;
  const key = formingTailKey(forming);
  if (!key || !forming?.bar) return held;
  if (held.formingTailKey === key) return held;
  const trades = held.formingTailTrades.filter(trade => trade.ts >= (forming.apiAuthorityBefore as number));
  if (!trades.length) return null;
  const last = trades[trades.length - 1];
  let high = forming.bar.high;
  let low = forming.bar.low;
  let volume = forming.bar.volume;
  for (const trade of trades) {
    high = Math.max(high, trade.price);
    low = Math.min(low, trade.price);
    volume += trade.volume;
  }
  return {
    ...forming.bar,
    high,
    low,
    close: last.price,
    volume,
    origin: "own_feed_aggregate+socket_tail",
    formingTailIdentity: held.formingTailIdentity,
    formingTailKey: key,
    formingTailLastEvent: last.fingerprint,
    formingTailLastTradeTs: last.ts,
    formingTailTrades: trades,
  };
}

/**
 * Fold one live sample into the today cell. Returns the new display value or
 * null when the sample may not touch it.
 */
export function formingSocketTail(
  forming: DeskSessionFormingBar | null | undefined,
  held: FormingTailBar | null | undefined,
  sample: DeskLiveSample,
  symbol: string,
): FormingTailBar | null {
  const key = formingTailKey(forming);
  if (!key || !forming?.bar) return null;
  const boundary = forming.apiAuthorityBefore as number;
  const ts = sample.tradeTs;
  if (upper(sample.code) !== upper(symbol) || upper(forming.symbol) !== upper(symbol)) return null;
  if (sample.axis !== forming.session || sample.priceBasis !== "raw") return null;
  if (ts == null || !Number.isSafeInteger(ts) || ts < boundary) return null;
  if (forming.sessionStartTs != null && ts < forming.sessionStartTs) return null;
  if (forming.nextBoundaryTs != null && ts >= forming.nextBoundaryTs) return null;
  if (!Number.isFinite(sample.price) || sample.price <= 0) return null;
  const previous = rebaseFormingSocketTail(forming, held);
  const fingerprint = `${ts}:${sample.price}:${sample.tradeVolume ?? 0}:${sample.accVolume ?? ""}`;
  if (previous && (previous.formingTailLastEvent === fingerprint || ts < previous.formingTailLastTradeTs)) {
    return null;
  }
  const base = previous ?? forming.bar;
  const volume = Math.max(0, sample.tradeVolume ?? 0);
  return {
    time: base.time,
    open: base.open,
    high: Math.max(base.high, sample.price),
    low: Math.min(base.low, sample.price),
    close: sample.price,
    volume: base.volume + volume,
    tradingDate: base.tradingDate,
    origin: "own_feed_aggregate+socket_tail",
    formingTailIdentity: formingTailIdentity(forming) as string,
    formingTailKey: key,
    formingTailLastEvent: fingerprint,
    formingTailLastTradeTs: ts,
    formingTailTrades: [...(previous?.formingTailTrades ?? []), { ts, price: sample.price, volume, fingerprint }],
  };
}
