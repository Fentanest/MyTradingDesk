import { parseUsSessionCode } from "@/components/markets/shared/us-session";
import { KR_SESSION_TO_VENUE } from "@/lib/api/session-authority";
import { orderbookClock, orderbookScope } from "./orderbook-evidence";
import { realtimeOrderbookStreamUrl, type SessionQuoteMarket, type AuctionIndication, type RealtimeStreamStates } from "@/lib/api/market";
import { buildLsLadder, bookObservationLabel } from "./orderbook";
import { createAuctionReceiver } from "./auction";
import { createFlushBuffer, openDeskSse, streamStates, type LsTickFrame } from "./stream";
import type { DeskLiveContext, DeskLiveBookFrame, DeskRealtimeState } from "./types";

type BookFrame = RealtimeStreamStates & {
  axis?: string;
  present?: boolean;
  session_code?: string;
  date?: string; hotime?: string; tz?: string;
  stock_code?: string;
  ask_prices?: number[];
  ask_volumes?: number[];
  bid_prices?: number[];
  bid_volumes?: number[];
  total_ask_volume?: number;
  total_bid_volume?: number;
  recv_ts?: number;
};

export function resolveDeskOrderbookStreamSession(
  market: "kr" | "us",
  session: string,
  usAuthority: DeskLiveContext["usAuthority"],
) {
  if (market === "kr") {
    return session === "J" || session === "NX" || session === "UN" ? session : null;
  }
  if (usAuthority?.state !== "open") return null;
  const active = usAuthority.active_session;
  const canonical = parseUsSessionCode(active ?? "");
  if (!canonical || canonical === "closed" || canonical !== active) return null;
  return session === "" || parseUsSessionCode(session) === canonical ? canonical : null;
}

// 국장·미장은 동일한 버스/SSE/사다리/정리 경로를 사용한다.
export function createDeskOrderbookStream(market: "kr" | "us", normalizeCode: (code: string) => string) {
  return function openOrderbookStream(
    ctx: DeskLiveContext,
    onBook: (
      book: DeskLiveBookFrame,
      tradeStrength: number | null,
      syncedAt: string,
    ) => void,
    onDown: (error: string) => void,
    onAlive?: () => void,
    onAuction?: (row: AuctionIndication | null) => void,
    onReceived?: (book: DeskLiveBookFrame, strength: number | null) => void,
    onState?: (state: DeskRealtimeState) => void,
    onSnapshot?: (book: DeskLiveBookFrame) => void,
  ): () => void {
    const session = market === "kr"
      ? resolveDeskOrderbookStreamSession(market, ctx.session, undefined)
      : parseUsSessionCode(ctx.session ?? "");
    if (!session || session === "closed") return () => {};
    if (market === "us" && ctx.usAuthority &&
        resolveDeskOrderbookStreamSession(market, session, ctx.usAuthority) === null) return () => {};

    const axis = market === "kr" ? KR_SESSION_TO_VENUE[session as SessionQuoteMarket] : session;
    const code = normalizeCode(ctx.code);
    if (!code) {
      onDown("선택 종목이 없어 호가 스트림을 열지 않습니다");
      return () => {};
    }
    // 체결강도는 호가 프레임에 실리지 않는다 — 같은 연결의 tick 이벤트에서 받아
    // 다음 호가 프레임에 얹는다(REST 폴백에는 아예 없는 값이다).
    const auction = market === "kr" ? createAuctionReceiver(code, session, (row) => onAuction?.(row)) : null;
    auction?.reset();
    let strength: number | null = null;
    const buffer = createFlushBuffer<DeskLiveBookFrame>((batch) => {
      const latest = batch[batch.length - 1];
      if (latest) onBook(latest, strength, latest.quotedLabel ?? "호가 시각 없음");
    });
    const stateOf = (raw: RealtimeStreamStates) => {
      const state = streamStates(raw, code)[code];
      if (state) onState?.(state);
    };
    const bookOf = (raw: BookFrame): DeskLiveBookFrame | null => {
      if (raw.present === false || normalizeCode(raw.stock_code ?? "") !== code ||
          (market === "kr" ? raw.axis !== axis : raw.session_code !== axis)) return null;
      const { asks, bids } = buildLsLadder(raw);
      if (asks.length === 0 && bids.length === 0) return null;
      return {
        code, scopeKey: orderbookScope(market, session, code),
        clockKey: orderbookClock(raw, market), asks, bids,
        quotedLabel: bookObservationLabel(raw),
        totalAsk: raw.total_ask_volume ?? 0, totalBid: raw.total_bid_volume ?? 0,
        ts: Number.isFinite(raw.recv_ts) ? raw.recv_ts : undefined,
        receivedAt: performance.now(),
      };
    };
    const stateEvent = (data: string) => {
      onAlive?.();
      try { stateOf(JSON.parse(data)); } catch { /* malformed frame */ }
    };
    const close = openDeskSse(
      realtimeOrderbookStreamUrl([code], market === "kr" ? session as SessionQuoteMarket : "us",
        market === "us" ? axis : undefined, ctx.deskDemand),
      {
      events: {
        hb: () => onAlive?.(),
        axis: (data) => { stateEvent(data); auction?.axis(data); },
        subscription: stateEvent,
        auction: (data) => { onAlive?.(); auction?.auction(data); },
        snapshot: (data) => {
          try {
            const raw = JSON.parse(data) as RealtimeStreamStates & { code: string; orderbook?: BookFrame };
            if (raw.code !== code) return;
            stateOf(raw);
            const book = raw.orderbook && bookOf(raw.orderbook);
            if (book) onSnapshot?.(book);
          } catch { /* malformed frame */ }
        },
        orderbook: (data) => {
          onAlive?.();
          try {
            const raw = JSON.parse(data) as BookFrame;
            const book = bookOf(raw);
            if (!book) return;
            stateOf(raw);
            onReceived?.(book, strength);
            buffer.push(book);
          } catch { /* malformed frame */ }
        },
        tick: (data) => {
          onAlive?.();
          try {
            const raw = JSON.parse(data) as LsTickFrame;
            const frameCode = normalizeCode(raw.code ?? "");
            if (frameCode !== code || (market === "kr" && raw.feed_mode !== axis)) return;
            // **가격은 취하지 않는다** — 이 파일 상단 (b) 주석 참고.
            if (typeof raw.strength === "number" && Number.isFinite(raw.strength)) {
              strength = raw.strength;
            }
          } catch {
            // 손상 프레임은 버린다.
          }
        },
      },
      onDown,
      onDisconnect: () => {
        auction?.reset();
        strength = null;
        buffer.cancel();
        onDown("호가 스트림 재연결 중 — 보조 조회");
      },
      labels: {
        rejected: "호가 스트림 거절됨 — 폴링으로 복귀",
        retrying: "호가 스트림 재연결 중 — 폴링으로 복귀",
      },
    });
    return () => {
      close();
      buffer.cancel();
    };
  }

}
