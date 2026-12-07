import type { AuctionIndication, SessionQuoteMarket } from "@/lib/api/market";

export const AUCTION_CAPABILITY = "auction_indication_v1";
const states = new Set(["available", "pending", "unavailable", "unconfirmed", "stale", "ended", "invalidated"]);
export function decodeAuction(value: unknown, code: string, market: string): AuctionIndication | null {
  if (!value || typeof value !== "object") return null;
  const row = value as AuctionIndication;
  const venue = ({ J: "krx", NX: "nxt", UN: "unified" } as Record<string, string>)[market];
  if (row.schema_version !== 1 || row.symbol !== code || row.venue !== venue || !states.has(row.state)) return null;
  if (row.phase !== null && row.phase !== "opening_auction" && row.phase !== "closing_auction") return null;
  if (row.state === "available" && (!row.activation_id || !row.source_time || row.recv_ts == null)) return null;
  return row;
}
const decimal = (value: string | null | undefined, positive: boolean): number | null => {
  if (typeof value !== "string" || !/^\d+(?:\.\d+)?$/.test(value)) return null;
  const number = Number(value);
  return Number.isFinite(number) && (positive ? number > 0 : number >= 0) ? number : null;
};
export function auctionPresentation(row: AuctionIndication | null | undefined, code: string, market: string) {
  const current = decodeAuction(row, code, market as SessionQuoteMarket);
  const phase = current?.phase ?? null;
  const price = current?.state === "available" ? decimal(current.expected_price, true) : null;
  const volume = current?.state === "available" ? decimal(current.expected_volume, false) : null;
  // A ended/invalidated row has no current auction, so its phase note must not
  // survive (NXT/unified outside the auction window).
  const noteVisible = current != null && current.state !== "ended" && current.state !== "invalidated";
  return {
    expectedPrice: price != null && volume != null ? price : null,
    expectedVolume: price != null && volume != null ? volume : null,
    auctionNote: noteVisible ? (phase === "opening_auction" ? "시가 단일가 접수 중" : phase === "closing_auction" ? "종가 단일가 접수 중" : null) : null,
  };
}

/** Each SSE connection negotiates capability anew. Drop old values on ANY loss,
 * including EventSource's automatic reconnect before the general error threshold. */
export function createAuctionReceiver(code: string, market: string, emit: (row: AuctionIndication | null) => void) {
  let capable = false;
  return {
    reset() { capable = false; emit(null); },
    axis(data: string) {
      try { capable = (JSON.parse(data).capabilities ?? []).includes(AUCTION_CAPABILITY); } catch { capable = false; }
      if (!capable) emit(null);
    },
    auction(data: string) {
      if (!capable) return;
      try { emit(decodeAuction(JSON.parse(data), code, market)); } catch { emit(null); }
    },
  };
}
