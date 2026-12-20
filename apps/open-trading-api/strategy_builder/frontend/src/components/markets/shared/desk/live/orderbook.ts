import { reconcileOrderbookEvidence, orderbookClock, orderbookScope, type OrderbookEvidence } from "./orderbook-evidence";
import { apiGet, ApiError } from "@/lib/api/client";
import type { LsRealtimeOrderbook } from "@/lib/api/market";
import type { DeskLiveContext, DeskDomainPatch } from "./types";
import { deskUserReason } from "../DeskEmptyState";
/**
 * 호가 사다리 매핑 — REST 스냅샷과 SSE 프레임이 **같은 함수**를 쓰기 위한 공용.
 *
 * LS REST `/realtime/orderbook`과 LS SSE `orderbook-stream`이 모두
 * "1호가부터 담긴 10칸 배열"이라는 같은 모양이라 매핑도 하나면 된다.
 */

import type { DeskLevel, DeskOrderbookMeta } from "../types";
import type { DeskLiveBookSnapshot, DeskLiveOverlay } from "./types";

/** 2초 공백은 조회 조건이다. 배지는 시각·내용으로 확인된 누락 증거를 쓴다. */
export function mergeDeskOrderbook(
  stream: DeskLiveBookSnapshot | null,
  polled: Pick<DeskLiveOverlay, "asks" | "bids" | "orderbookMeta">,
  connection: { connected: boolean; pipeAlive?: boolean; hasFrame?: boolean; scopeKey?: string; disconnectNote: string | null; axis?: DeskOrderbookMeta["axis"] },
  previous?: OrderbookEvidence | null,
): { asks?: DeskLevel[]; bids?: DeskLevel[]; meta?: DeskOrderbookMeta; evidence: OrderbookEvidence } {
  const result = reconcileOrderbookEvidence(stream,polled,{...connection,pipeAlive:connection.pipeAlive ?? connection.connected},previous);
  const chosen = result.chosen;
  if (!chosen) return { meta: result.meta, evidence: result.evidence };
  const meta = result.meta;
  if (result.useStream && result.stream) {
    const native = result.stream;
    return { asks: native.asks, bids: native.bids, evidence: result.evidence, meta: {
      tradeStrength: native.tradeStrength, tradeStrengthStatus: native.tradeStrength != null ? "live" : "idle",
      orderbookStrength: native.orderbookStrength, expectedPrice: meta?.expectedPrice ?? null, expectedVolume: meta?.expectedVolume ?? null,
      spread: native.spread, origin: "live", connected: result.state === "live", dataState: result.state,
      axis: connection.axis, scopeKey: native.scopeKey, clockKey: native.clockKey, totalAsk: native.totalAsk, totalBid: native.totalBid,
      disconnectNote: connection.disconnectNote, axisNote: null, sessionLabel: meta?.sessionLabel,
      syncedAt: native.syncedAt, ts: native.ts, receivedAt: native.receivedAt, error: meta?.error ?? null, orderEntryOnly: meta?.orderEntryOnly ?? false,
    } };
  }
  return { asks: chosen.asks, bids: chosen.bids, evidence: result.evidence,
    meta: chosen.meta?.origin === "live" ? { ...chosen.meta, connected: result.state === "live", dataState: result.state, axis: connection.axis ?? chosen.meta.axis, disconnectNote: connection.disconnectNote } : chosen.meta };
}

export type LsLadderArrays = {
  ask_prices?: number[];
  ask_volumes?: number[];
  bid_prices?: number[];
  bid_volumes?: number[];
};

/**
 * 10단계 배열 → 데스크 사다리.
 * 원본은 1호가(최우선)부터인데 화면 사다리는 **위쪽이 먼 매도호가**라 매도만
 * 역순으로 담는다. 결과적으로 `asks` 의 마지막 원소와 `bids` 의 첫 원소가
 * 최우선 호가다.
 */
export function buildLsLadder(ob: LsLadderArrays): {
  asks: DeskLevel[];
  bids: DeskLevel[];
} {
  const asks: DeskLevel[] = [];
  const bids: DeskLevel[] = [];
  const askCount = ob.ask_prices?.length ?? 0;
  for (let i = askCount - 1; i >= 0; i--) {
    const px = ob.ask_prices?.[i] ?? 0;
    if (px > 0) asks.push({ px, qty: ob.ask_volumes?.[i] ?? 0 });
  }
  const bidCount = ob.bid_prices?.length ?? 0;
  for (let i = 0; i < bidCount; i++) {
    const px = ob.bid_prices?.[i] ?? 0;
    if (px > 0) bids.push({ px, qty: ob.bid_volumes?.[i] ?? 0 });
  }
  return { asks, bids };
}

/**
 * 스프레드 — 최우선 매도(배열 끝) − 최우선 매수(배열 처음).
 *
 * 한쪽이 없으면 `null`이다. 종전의 0은 "미수신"과 locked(0)를 같은 값으로
 * 만들었고, 음수 crossed book도 별도 상태로 보존할 수 없었다.
 */
export function ladderSpread(asks: DeskLevel[], bids: DeskLevel[]): number | null {
  const bestAsk = asks[asks.length - 1]?.px;
  const bestBid = bids[0]?.px;
  return bestAsk != null && bestAsk > 0 && bestBid != null && bestBid > 0
    ? bestAsk - bestBid
    : null;
}

/** 스프레드 렌더 계약 — 미수신만 대시이고 0/음수/양수는 모두 실제 가격이다. */
export function formatOrderbookSpread(
  spread: number | null,
  price: (value: number) => string,
): string {
  return spread == null ? "―" : price(spread);
}

/** 매수 총잔량 ÷ 매도 총잔량 체결 압력(%). 양쪽이 비면 값을 지어내지 않는다. */
export function deriveOrderbookStrength(
  totalBidVolume: number,
  totalAskVolume: number,
) {
  if (!Number.isFinite(totalBidVolume) || !Number.isFinite(totalAskVolume) || totalBidVolume < 0 || totalAskVolume <= 0) return null;
  return Number(
    ((totalBidVolume / totalAskVolume) * 100).toFixed(1),
  );
}

/**
 * 호가 잔량 막대의 기준 잔량 — **지금 화면에 있는 20행의 최대값**이다.
 *
 * 종전에는 시장별 고정 상수(`presentation.depthScale` — 국장 320 / 미장 32)로
 * 나눴다. 그러면 대형주는 20행이 전부 100% 로 붙고 소형주는 전부 실오라기가
 * 되어, **분포를 한 눈에 읽으라는 화면에서 분포가 사라진다.**
 *
 * 하한 1 은 0 나눗셈 방어다(사다리가 전부 0 인 구간 — 단일가 직전 등).
 */
export function ladderPeakQty(asks: DeskLevel[], bids: DeskLevel[]): number {
  let peak = 1;
  for (const level of asks) if (level.qty > peak) peak = level.qty;
  for (const level of bids) if (level.qty > peak) peak = level.qty;
  return peak;
}

/**
 * 잔량 → 막대 폭(CSS width). `peak` 대비 백분율이다.
 *
 * 잔량 0 은 `"0%"` 를 돌려주지만 **호출부가 0 행에서는 막대를 아예 렌더하지
 * 않는다** — CSS 의 `min-width: 2px` 가 0 을 2px 로 부풀려 "잔량 없음"과
 * "아주 적음"이 같아 보이는 것을 막기 위해서다.
 */
export function ladderBarWidth(qty: number, peak: number): string {
  if (!(qty > 0) || !(peak > 0)) return "0%";
  return `${Math.min(100, (qty / peak) * 100)}%`;
}

/** 종목·축별 마지막 실시간 등록 결과(실패 사유, 성공이면 지움). 표시는 등록을 기다리지 않으므로 늦게 온 실패도 다음 조회에 사유로 실린다. */
const registrationFailures = new Map<string, string>();

/** P12 display endpoint: identity, original date and time come from the response. */
export async function fetchLastDeskOrderbook(ctx: DeskLiveContext, market: "kr" | "us", register?: () => Promise<unknown>): Promise<DeskDomainPatch> {
  const regKey = `${market}:${ctx.session}:${ctx.code}`;
  if (register) {
    // 마지막 관측 표시는 등록을 기다리지 않는다. 그러나 등록 실패는 삼키지 않고 사유로 남겨 화면에 싣는다.
    void register().then(
      () => { registrationFailures.delete(regKey); },
      (error: unknown) => { registrationFailures.set(regKey, error instanceof Error && error.message ? error.message : "원인 미상"); },
    );
  }
  const axis = market === "kr" ? ({ J: "krx", NX: "nxt", UN: "unified" } as Record<string, string>)[ctx.session]
    : ctx.session === "pre" ? "premarket" : ctx.session || "regular";
  if (!axis) throw new Error("호가 조회 실패");
  const params = new URLSearchParams({ codes: ctx.code, market, include_stale: "true", [market === "kr" ? "venue" : "session"]: axis });
  type Book = LsRealtimeOrderbook & {
    quote_axis: string; price_date: string; quoted_at: string | null; source: string;
    kind: string; display_only: boolean; query_failed: boolean; stale_reason?: string;
    closing_session?: "regular" | "after";
  };
  type Response = { market: string; quote_axis: string; orderbooks: Book[]; query_failed?: boolean; redis_failed?: boolean };
  const requestedAt = performance.now();
  let response: Response;
  try {
    response = await apiGet<Response>(`/api/markets/realtime/orderbook?${params}`, { signal: ctx.signal });
  } catch (error) {
    // Failure remains visible even when the response carries a valid last observation.
    if (!(error instanceof ApiError) || !error.payload || !("orderbooks" in error.payload)) throw error;
    response = error.payload as unknown as Response;
    response = { ...response, query_failed: true };
  }
  const axisMatches = response.market === market && response.quote_axis === axis;
  const matching = axisMatches
    ? response.orderbooks?.find(row => row.stock_code === ctx.code && row.quote_axis === axis) : undefined;
  const book = matching?.present ? matching : undefined;
  const closeFailure = matching?.stale_reason === "closed_book_failed" ? "마감 호가 조회 실패"
    : matching?.stale_reason === "closed_book_unverified" ? "마감 호가 확인 불가" : null;
  const redisFailure = response.redis_failed ? "실시간 호가 조회 실패" : null;
  if (!axisMatches && response.quote_axis != null) throw new Error(`호가 축 불일치(요청 ${market}/${axis} · 응답 ${response.market}/${response.quote_axis})`);
  if (!book) {
    if (closeFailure) throw new Error([closeFailure, redisFailure].filter(Boolean).join(" · "));
    // Normal closed/off-hours absence is not a lookup failure. The server marks
    // the row present:false with a known absence reason and no failure flags;
    // show the same neutral "not observed yet" state as an unsubscribed symbol.
    const matchingAbsent = matching !== undefined && matching.present === false &&
      (matching.stale_reason === "last_known_absent" || matching.stale_reason === "last_known_stale_orderbook") &&
      !matching.query_failed;
    const absent = axisMatches && response.market === market && response.quote_axis === axis &&
      !response.query_failed && !response.redis_failed && matchingAbsent;
    if (absent) return { overlay: {}, partialNote: "아직 관측된 호가가 없습니다. 수신하면 표시됩니다." };
    throw new Error("호가 자료 없음");
  }
  if (!book.price_date || !book.source) throw new Error("호가 자료 확인 필요");
  const queryFailed = response.query_failed === true || book.query_failed === true;
  const { asks, bids } = buildLsLadder(book);
  if (!asks.length && !bids.length) throw new Error("호가 자료 없음(빈 호가)");
  // 저장된 마지막 호가는 보조 표시로 남기되, 조회·등록 실패 사실과 사유를 함께 싣는다.
  const failures = [
    closeFailure,
    redisFailure ?? (queryFailed && !closeFailure ? "호가 조회 실패" : null),
    registrationFailures.has(regKey) ? `실시간 호가 등록 실패(${deskUserReason(registrationFailures.get(regKey))}) — 마지막 관측값을 표시 중` : null,
  ].filter((reason): reason is string => reason !== null);
  const zone = market === "us" ? "America/New_York" : "Asia/Seoul";
  const when = book.quoted_at && Number.isFinite(Date.parse(book.quoted_at))
    ? new Intl.DateTimeFormat("ko-KR", { timeZone: zone, year: "numeric", month: "2-digit", day: "2-digit", hour: "2-digit", minute: "2-digit", second: "2-digit", hourCycle: "h23" }).format(new Date(book.quoted_at))
    : `${book.price_date} · 시각 없음`;
  return {
    overlay: { asks, bids, orderbookMeta: {
      tradeStrength: null, tradeStrengthStatus: "idle", orderbookStrength: market === "us" && [...asks, ...bids].every(level => level.qty === 0) ? null : deriveOrderbookStrength(book.total_bid_volume, book.total_ask_volume),
      expectedPrice: null, expectedVolume: null, spread: ladderSpread(asks, bids), origin: "live", connected: false,
      queryFailed, scopeKey: orderbookScope(market,ctx.session,ctx.code), clockKey: orderbookClock(book,market,book.quoted_at), requestedAt, totalAsk: book.total_ask_volume, totalBid: book.total_bid_volume,
      ...(book.stale_reason === "closed_book_verified" ? { closingBook: true, closingSession: book.closing_session } : {}),
      syncedAt: `${when} ${market === "us" ? "ET" : "KST"}`, ts: book.recv_ts, receivedAt: performance.now(),
      orderEntryOnly: false, displayOnly: true, priceDate: book.price_date, quotedAt: book.quoted_at, source: book.source,
      sessionLabel: ({ krx: "KRX", nxt: "NXT", unified: "통합", regular: "정규장", premarket: "프리마켓", after: "애프터마켓", daytime: "주간거래" } as Record<string, string>)[axis],
      ...(market === "kr" ? { axis: ctx.session as "J" | "NX" | "UN" } : {}),
      error: failures.join(" · ") || null,
    } },
    partialNote: closeFailure ? [...failures, `마지막 저장 호가 ${when} KST`].join(" · ")
      : queryFailed ? `${redisFailure ?? "호가 조회 실패"} · 마지막 호가` : undefined,
  };
}

export function bookObservationLabel(book: { date?: string; hotime?: string; tz?: string }): string {
  const date = (book.date ?? "").replaceAll("-", "");
  const time = (book.hotime ?? "").replaceAll(":", "");
  const zone = book.tz === "Asia/Seoul" ? "KST" : book.tz === "America/New_York" ? "ET" : "";
  if (!/^\d{8}$/.test(date) || !/^\d{6}$/.test(time) || !zone) return "호가 시각 없음";
  return `${date.slice(0,4)}-${date.slice(4,6)}-${date.slice(6)} ${time.slice(0,2)}:${time.slice(2,4)}:${time.slice(4)} ${zone}`;
}
