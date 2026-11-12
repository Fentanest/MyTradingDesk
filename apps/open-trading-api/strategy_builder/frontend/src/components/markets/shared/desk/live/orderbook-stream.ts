import { orderbookClock, orderbookScope } from "./orderbook-evidence";
import { realtimeOrderbookStreamUrl, type SessionQuoteMarket, type AuctionIndication } from "@/lib/api/market";
import { buildLsLadder, bookObservationLabel } from "./orderbook";
import { createAuctionReceiver } from "./auction";
import { createFlushBuffer, openDeskSse, type LsTickFrame } from "./stream";
import type { DeskLiveContext, DeskLiveBookFrame } from "./types";

type BookFrame = {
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
  ): () => void {
    const code = normalizeCode(ctx.code);
    if (!code) {
      onDown("선택 종목이 없어 호가 스트림을 열지 않습니다");
      return () => {};
    }
    // 체결강도는 호가 프레임에 실리지 않는다 — 같은 연결의 tick 이벤트에서 받아
    // 다음 호가 프레임에 얹는다(REST 폴백에는 아예 없는 값이다).
    const auction = market === "kr" ? createAuctionReceiver(code, ctx.session, (row) => onAuction?.(row)) : null;
    auction?.reset();
    let strength: number | null = null;
    const buffer = createFlushBuffer<DeskLiveBookFrame>((batch) => {
      const latest = batch[batch.length - 1];
      if (latest) onBook(latest, strength, latest.quotedLabel ?? "호가 시각 없음");
    });
    const close = openDeskSse(
      realtimeOrderbookStreamUrl([code], market === "kr" ? ctx.session as SessionQuoteMarket : "us", market === "us" ? ctx.session : undefined),
      {
      events: {
        // 게이트웨이 하트비트(5초). **데이터가 아니라 파이프**의 생존 신호다 —
        // 빈 시장에도 계속 온다. 종전에는 `: ping` SSE **주석**이라 EventSource
        // 가 이벤트를 발생시키지 않아 브라우저에서 볼 수 없었다.
        hb: () => onAlive?.(),
        axis: (data) => { onAlive?.(); auction?.axis(data); },
        auction: (data) => { onAlive?.(); auction?.auction(data); },
        orderbook: (data) => {
          const receivedAt = performance.now();
          onAlive?.();
          try {
            const raw = JSON.parse(data) as BookFrame;
            const frameCode = normalizeCode(raw.stock_code ?? "");
            if (!frameCode || frameCode !== code) return;
            if (market === "us" && raw.session_code !== (ctx.session === "pre" ? "premarket" : ctx.session)) return;
            const { asks, bids } = buildLsLadder(raw);
            if (asks.length === 0 && bids.length === 0) return;
            const book: DeskLiveBookFrame = {
              code,
            scopeKey: orderbookScope(market, ctx.session, code),
            clockKey: orderbookClock(raw, market),
              asks,
              bids,
              quotedLabel: bookObservationLabel(raw),
              totalAsk: raw.total_ask_volume ?? 0,
              totalBid: raw.total_bid_volume ?? 0,
              ts: Number.isFinite(raw.recv_ts) ? Number(raw.recv_ts) : undefined,
              receivedAt,
            };
            onReceived?.(book, strength);
            buffer.push(book);
          } catch {
            // 손상 프레임은 버린다.
          }
        },
        tick: (data) => {
          onAlive?.();
          try {
            const raw = JSON.parse(data) as LsTickFrame;
            const frameCode = normalizeCode(raw.code ?? "");
            if (frameCode && frameCode !== code) return;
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
