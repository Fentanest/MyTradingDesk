import { normalizeDomesticStockCode } from "@/lib/domestic-stock-code";
/**
 * 데스크 SSE 공용 배선 — 연결/재연결 · 200ms 배치 · 체결 테이프 리듀서.
 *
 * ── 왜 한 곳에 모으나 ──────────────────────────────────────────────────
 * 같은 EventSource 보일러플레이트(백오프, CLOSED 판정, 정리)가 `tape.ts`,
 * `investor.ts`, `useSelectedLiveOrderbook.ts`, `useContinuousTicker.ts` 에
 * 네 번 복붙돼 있었고 그때마다 세부가 조금씩 달랐다(어떤 곳은 CLOSED 를 안 보고,
 * 어떤 곳은 배치가 없다). 시세·호가 배선을 추가하면서 그 규약을 여기 한 번만
 * 적는다.
 *
 * ── 재연결 규약 ────────────────────────────────────────────────────────
 * EventSource 는 네트워크 오류에는 스스로 재접속하지만 **비 2xx 응답에는
 * 재접속하지 않고 즉시 CLOSED** 로 죽는다(게이트웨이 400/503). 오류 횟수만
 * 세면 errorStreak 이 1 에서 멈춰 스트림이 조용히 사라지므로 `readyState` 로
 * 영구 실패를 구분해 곧바로 백오프 재시도로 넘긴다 — `investor.ts` 선례.
 *
 * ── onopen 은 "살아 있음"의 근거가 아니다 ──────────────────────────────
 * onopen 은 응답 **헤더** 도착 시점이라, 프록시가 본문을 버퍼링하면 열린 채로
 * 굶는다. 그래서 이 파일은 onopen 에서 상태를 바꾸지 않는다. 신선도 판정은
 * 소비자가 "프레임을 실제로 반영한 시각"으로만 해야 한다
 * (`useSelectedLiveOrderbook.ts:80-83` 과 같은 원칙).
 *
 * Track 2에서 같은 EventSource 오류 임계값·2s→30s 지수 백오프를 쓰던
 * investor 스트림도 이 배선을 채택했다. KIS notice는 WebSocket 동적 import와
 * subscribe/close 순서 계약이 달라 이 EventSource 헬퍼에 합치지 않는다.
 */

import {
  realtimeQuoteStreamUrl,
  type DeskStreamDemand,
  type LastKnownPriceQuote,
  type RealtimeStreamStates,
  type SessionQuoteMarket,
} from "@/lib/api/market";
import { reportWebSessionSuspect, webSessionEnded } from "@/lib/api/web-session";
import type { DeskTrade } from "../types";
import { marketRulesFor } from "./market-rules";
import { quoteStreamCodes } from "./domain-factories";
import type { DeskLiveAdapter, DeskLiveStreamContext } from "./types";
import {
  nowTimeLabel,
  type DeskLiveAxis,
  type DeskLiveQuoteFrame,
  type DeskLiveQuoteSnapshot,
  type DeskRealtimeState,
  type DeskRealtimeStates,
} from "./types";

const ERROR_THRESHOLD = 5;
const BACKOFF_BASE_MS = 2_000;
const BACKOFF_MAX_MS = 30_000;

/**
 * 배치 flush 주기(ms). 기존 데스크 `useContinuousTicker` 의 SSE 배치와 같은 값.
 * 본장 실측 프레임률이 2종목 37.5/s 라 구독 6종목이면 100/s 대가 되는데, 그걸
 * 그대로 setState 로 흘리면 초당 100 리렌더다. 200ms 로 묶으면 5Hz 고정.
 */
export const DESK_STREAM_FLUSH_MS = 200;

function lastKnownEpoch(value: string | null): number | null {
  if (value == null) return null;
  const parsed = Date.parse(value);
  return Number.isFinite(parsed) ? parsed : null;
}

/**
 * 표시 전용 REST 스냅샷을 고빈도 store 모양으로 정규화한다. `ts=0`이 의도적이다:
 * 서버 snapshot은 체결 이벤트가 아니므로 차트·테이프·평가의 freshness 근거가
 * 될 수 없다. 서버가 밝힌 축/날짜/시각/원천은 하나도 덮어쓰지 않는다.
 */
export function toLastKnownQuoteSnapshot(
  raw: LastKnownPriceQuote,
  market: "kr" | "us",
): DeskLiveQuoteSnapshot | null {
  if (raw.market !== market || raw.price == null || !(raw.price > 0)) return null;
  const rules = marketRulesFor(market);
  const axis: DeskLiveAxis | null = rules.lastKnownAxis(raw.quote_axis);
  const symbol = raw.symbol.trim().toUpperCase();
  if (!rules.lastKnownCodeAccepted(raw.symbol)) return null;
  const code = market === "kr" ? normalizeDomesticStockCode(raw.symbol) : symbol;
  if (!axis || !code) return null;
  const secondary = raw.secondary_observation;
  const secondarySession = secondary ? rules.lastKnownAxis(secondary.session) : null;
  return {
    kind: raw.kind,
    code,
    price: raw.price,
    change: Number.isFinite(raw.change) ? raw.change! : null,
    changeRate: Number.isFinite(raw.change_pct) ? raw.change_pct! : null,
    open: Number.isFinite(raw.open) && raw.open! > 0 ? raw.open : null,
    high: Number.isFinite(raw.high) && raw.high! > 0 ? raw.high : null,
    low: Number.isFinite(raw.low) && raw.low! > 0 ? raw.low : null,
    volume: Number.isFinite(raw.volume) && raw.volume! >= 0 ? raw.volume : null,
    strength: Number.isFinite(raw.strength) ? raw.strength! : null,
    tradeTime: "",
    ts: 0,
    axis,
    tradingDate: raw.price_date || null,
    source: raw.source,
    priceDate: raw.price_date,
    quotedAt: lastKnownEpoch(raw.quoted_at),
    observedAt: lastKnownEpoch(raw.observed_at),
    staleReason: raw.stale_reason,
    durableAt: lastKnownEpoch(raw.durable_at),
    ...(raw.reference_trading_date?{referenceTradingDate:raw.reference_trading_date}:{}),
    ...(raw.previous_close_date?{previousCloseDate:raw.previous_close_date}:{}),
    ...(raw.requested_axis!=null?{requestedAxis:rules.lastKnownAxis(raw.requested_axis),requestedAxisOpen:raw.requested_axis_open,requestedAxisDate:raw.requested_axis_date}:{}),
    ...(raw.requested_axis_start_at ? {requestedAxisStart:lastKnownEpoch(raw.requested_axis_start_at)} : {}),
    ...(raw.requested_axis_end_at ? {requestedAxisEnd:lastKnownEpoch(raw.requested_axis_end_at),requestedAxisIncomplete:raw.requested_axis_incomplete === true,requestedAxisFallbackBefore:lastKnownEpoch(raw.requested_axis_fallback_before ?? null)} : {}),
    ...(raw.poll_interval_ms!=null?{pollIntervalMs:raw.poll_interval_ms}:{}),
    ...(raw.cache_observed_at ? {cacheObservedAt:lastKnownEpoch(raw.cache_observed_at)} : {}),
    ...(Number.isFinite(raw.previous_close) ? {previousClose:raw.previous_close} : {}),
    ...(raw.basis_start ? {basisStart:lastKnownEpoch(raw.basis_start),basisEnd:lastKnownEpoch(raw.basis_end??null),basisSession:raw.basis_session} : {}),
    ...(secondary && secondarySession ? { secondaryObservation: {
      session: secondarySession,
      price: secondary.price,
      priceDate: secondary.price_date ?? "",
      quotedAt: lastKnownEpoch(secondary.quoted_at),
      ...(secondary.source ? { source: secondary.source } : {}),
      status: secondary.status,
    } } : {}),
  };
}

export type DeskSseHandlers = {
  /** 기본 `message` 이벤트(네임드 이벤트가 없는 스트림). */
  onMessage?: (data: string) => void;
  /** 네임드 이벤트 핸들러 — `{ orderbook: fn, tick: fn }`. */
  events?: Record<string, (data: string) => void>;
  onDown: (error: string) => void;
  onDisconnect?: () => void;
  onOpen?: () => void;
  /** onDown 문구. `rejected`=게이트웨이가 요청 자체를 거절, `retrying`=재연결 중. */
  labels: { connectFailed?: string; rejected: string; retrying: string };
};

/**
 * SSE 연결 하나를 열고 정리 함수를 돌려준다. 프레임 파싱/배치는 호출자 몫이다
 * (스트림마다 프레임 모양이 달라 여기서 일반화하면 any 가 새어 나온다).
 */
export function openDeskSse(url: string, handlers: DeskSseHandlers): () => void {
  if (typeof window === "undefined" || typeof EventSource === "undefined") {
    handlers.onDown("이 브라우저에서는 실시간 연결을 사용할 수 없습니다");
    return () => {};
  }

  let source: EventSource | null = null;
  let retryTimer: number | null = null;
  let errorStreak = 0;
  let backoffMs = BACKOFF_BASE_MS;
  let closed = false;

  const connect = () => {
    if (closed) return;
    try {
      source = new EventSource(url);
    } catch {
      handlers.onDown(handlers.labels.connectFailed ?? handlers.labels.retrying);
      return;
    }
    const connection = source;
    const current = () => !closed && source === connection;
    source.onopen = () => {
      if (!current()) return;
      handlers.onOpen?.();
      // 헤더만 왔을 뿐이므로 상태는 바꾸지 않는다(파일 상단 주석). 백오프만 초기화.
      errorStreak = 0;
      backoffMs = BACKOFF_BASE_MS;
    };
    if (handlers.onMessage) {
      const onMessage = handlers.onMessage;
      source.onmessage = (event) => { if (current()) onMessage(event.data as string); };
    }
    if (handlers.events) {
      for (const [name, handler] of Object.entries(handlers.events)) {
        source.addEventListener(name, (event) =>
          { if (current()) handler((event as MessageEvent).data as string); },
        );
      }
    }
    source.onerror = () => {
      if (!current()) return;
      handlers.onDisconnect?.();
      // 로그인 세션이 끝나면 서버가 스트림을 종료 이벤트 없이 닫거나 401 로 거절한다.
      // 본문을 읽을 수 없으므로 status 확인을 요청하고, 끝났으면 다시 붙지 않는다.
      reportWebSessionSuspect();
      errorStreak += 1;
      // CLOSED = 브라우저가 재연결을 포기한 상태(비 2xx 등). 더 기다리지 않는다.
      const rejected = source?.readyState === EventSource.CLOSED;
      if (!rejected && errorStreak < ERROR_THRESHOLD) return;
      source?.close();
      source = null;
      handlers.onDown(rejected ? handlers.labels.rejected : handlers.labels.retrying);
      if (retryTimer != null) window.clearTimeout(retryTimer);
      retryTimer = window.setTimeout(() => {
        errorStreak = 0;
        if (webSessionEnded()) return;
        connect();
      }, backoffMs);
      backoffMs = Math.min(backoffMs * 2, BACKOFF_MAX_MS);
    };
  };

  connect();

  return () => {
    closed = true;
    source?.close();
    source = null;
    if (retryTimer != null) window.clearTimeout(retryTimer);
  };
}

/* ── 배치 flush ────────────────────────────────────────────────────────── */

/**
 * 프레임을 모았다가 `DESK_STREAM_FLUSH_MS` 마다 한 번에 넘기는 버퍼.
 * `cancel()` 은 대기 중인 타이머까지 지운다 — 정리 후 늦은 flush 가 죽은 구독의
 * 값을 새 문맥에 흘리는 것을 막는다.
 */
export function createFlushBuffer<T>(
  flush: (batch: T[]) => void,
): { push: (item: T) => void; cancel: () => void } {
  let buffer: T[] = [];
  let timer: number | null = null;
  return {
    push(item: T) {
      buffer.push(item);
      if (timer != null) return;
      timer = window.setTimeout(() => {
        timer = null;
        if (buffer.length === 0) return;
        const batch = buffer;
        buffer = [];
        flush(batch);
      }, DESK_STREAM_FLUSH_MS);
    },
    cancel() {
      buffer = [];
      if (timer != null) window.clearTimeout(timer);
      timer = null;
    },
  };
}

/* ── 체결 테이프 리듀서 ────────────────────────────────────────────────── */

/** 테이프 최대 행 수 — 화면에 보이는 것보다 넉넉히. */
export const TAPE_MAX_ROWS = 60;

/**
 * LS tick 프레임에는 체결 방향 필드가 없다. 업틱/다운틱 규칙으로 추정한다
 * (직전 체결가 대비 상승=매수, 하락=매도, 동일=직전 방향 유지) — 실 데스크
 * 체결창과 같은 관행이다.
 *
 * 순수 리듀서로 떼어 둔 이유: 시세 스트림 1연결에서 나온 프레임으로 테이프를
 * 만들어야 하기 때문에(체결 전용 연결을 따로 열지 않는다) 연결 코드와 분리가
 * 필요했다.
 *
 * `seed` 는 화면 진입 때 증권사에서 한 번 읽은 최근 체결(최신→과거)을 넣는다.
 * 체결번호가 없어 중복은 **날짜를 포함한 실제 체결 시각**으로 자른다 — 초기 목록의
 * 마지막 체결(거래일+시각)보다 이른 실시간은 이미 목록에 있으므로 버리고, 같은 시각은
 * (가격·수량) 짝을 초기 목록 몫만큼만 중복으로 보며(남는 짝은 새 체결로 **추가**한다),
 * 그 뒤는 모두 추가한다. 시각만으로 자르지 않는다: 초기 목록이나 실시간 체결 한쪽에
 * 거래일이 없으면(국장 TR 은 날짜를 주지 않는다) 같은 거래일임을 확인할 수 없으므로
 * **어떤 체결도 시각으로 지우지 않고**, 초기 목록 안에 정확히 같은 (시각·가격·수량)
 * 행이 있는 먼저 받은 실시간만 중복으로 본다. 실시간이 seed 보다 먼저 도착해 있어도
 * 같은 규칙으로 합쳐 새 체결을 덮지 않는다. 한계: 같은 거래일·같은 초·같은 가격·수량의
 * 서로 다른 체결은 초기 목록 몫만큼은 구별할 수 없다.
 */
export type TapeRow = { price: number; qty: number; tradeTime: string; tradingDate?: string | null };

type TapeEntry = DeskTrade & { date: string | null };

export function createTapeReducer(): {
  push: (row: TapeRow) => void;
  seed: (rowsNewestFirst: TapeRow[]) => void;
  rows: () => DeskTrade[];
  reset: () => void;
} {
  let entries: TapeEntry[] = []; // 최신 → 과거
  let view: DeskTrade[] = [];
  let lastPrice: number | null = null;
  let lastSide: DeskTrade["side"] = "매수";
  // 초기 목록 경계. dated: 모든 seed 행에 거래일이 있어 (거래일, 시각)으로 자른다.
  let cutoff: { dated: boolean; at: string; pairs: Map<string, number>; all: Map<string, number> } | null = null;
  const pair = (price: number, qty: number, time: string) => `${time}|${price}|${qty}`;
  const stamp = (date: string, time: string) => `${date}T${time}`;
  const admit = (row: { price: number; qty: number; tradeTime: string; tradingDate: string | null }, preSeed: boolean): boolean => {
    if (cutoff == null) return true;
    if (!cutoff.dated || row.tradingDate == null) {
      // 같은 거래일 확인 불가 — 시각으로 지우지 않는다. 먼저 받은 실시간 중 seed 와 정확히 같은 행만 중복.
      if (!preSeed) return true;
      const key = pair(row.price, row.qty, row.tradeTime);
      const left = cutoff.all.get(key) ?? 0;
      if (left <= 0) return true;
      cutoff.all.set(key, left - 1);
      return false;
    }
    const at = stamp(row.tradingDate, row.tradeTime);
    if (at > cutoff.at) return true;
    if (at < cutoff.at) return false;
    const key = pair(row.price, row.qty, row.tradeTime);
    const left = cutoff.pairs.get(key) ?? 0;
    if (left <= 0) return true;
    cutoff.pairs.set(key, left - 1);
    return false;
  };
  const append = (price: number, qty: number, tradeTime: string, date: string | null) => {
    if (lastPrice != null) {
      if (price > lastPrice) lastSide = "매수";
      else if (price < lastPrice) lastSide = "매도";
    }
    lastPrice = price;
    entries = [{ t: tradeTime, px: price, qty, side: lastSide, date }, ...entries];
  };
  const publish = () => {
    entries = entries.slice(0, TAPE_MAX_ROWS);
    view = entries.map(({ t, px, qty, side }) => ({ t, px, qty, side }));
  };
  return {
    push({ price, qty, tradeTime, tradingDate }) {
      if (!(price > 0) || !(qty > 0)) return;
      const date = tradingDate ?? null;
      if (!admit({ price, qty, tradeTime, tradingDate: date }, false)) return;
      append(price, qty, tradeTime, date);
      publish();
    },
    seed(rowsNewestFirst) {
      const seeded = rowsNewestFirst.filter((r) => r.price > 0 && r.qty > 0);
      if (seeded.length === 0) return;
      const live = [...entries].reverse(); // 오래된 → 최신
      const dated = seeded.every((r) => r.tradingDate != null);
      const all = new Map<string, number>();
      for (const r of seeded) {
        const key = pair(r.price, r.qty, r.tradeTime);
        all.set(key, (all.get(key) ?? 0) + 1);
      }
      let at = "";
      const pairs = new Map<string, number>();
      if (dated) {
        at = seeded.reduce((max, r) => (stamp(r.tradingDate!, r.tradeTime) > max ? stamp(r.tradingDate!, r.tradeTime) : max), "");
        for (const r of seeded) {
          if (stamp(r.tradingDate!, r.tradeTime) !== at) continue;
          const key = pair(r.price, r.qty, r.tradeTime);
          pairs.set(key, (pairs.get(key) ?? 0) + 1);
        }
      }
      cutoff = { dated, at, pairs, all };
      entries = [];
      lastPrice = null;
      lastSide = "매수";
      for (const r of [...seeded].reverse()) append(r.price, r.qty, r.tradeTime, r.tradingDate ?? null);
      for (const t of live) if (admit({ price: t.px, qty: t.qty, tradeTime: t.t, tradingDate: t.date }, true)) append(t.px, t.qty, t.t, t.date);
      publish();
    },
    rows: () => view,
    reset() {
      entries = [];
      view = [];
      lastPrice = null;
      lastSide = "매수";
      cutoff = null;
    },
  };
}

/** LS `trade_time`("HHMMSS") → "HH:MM:SS". 못 읽으면 로컬 시각으로 대체. */
export function frameTimeLabel(raw: string | undefined): string {
  const digits = `${raw ?? ""}`.replace(/\D/g, "");
  if (digits.length >= 6) {
    return `${digits.slice(0, 2)}:${digits.slice(2, 4)}:${digits.slice(4, 6)}`;
  }
  return nowTimeLabel();
}

/* ── 시세 스트림(md:tick) 공용 배선 ────────────────────────────────────── */

/**
 * 게이트웨이가 흘리는 `LsRealtimeQuote` 원본. 국장 6자리 코드든 미장 심볼이든
 * **같은 채널·같은 모양**이라(실측: `{"code":"TSLA","feed_mode":"unified",…}`)
 * 두 시장이 이 매퍼 하나를 공유한다 — 부호 보정·양수 가드를 두 벌로 두면
 * 시장마다 다르게 어긋난다.
 */
export type LsTickFrame = {
  code?: string;
  feed_mode?: string;
  seq?: number;
  business_date?: string;
  market_cls_code?: string;
  price?: number;
  change?: number;
  change_pct?: number;
  trade_volume?: number;
  acc_volume?: number;
  open?: number;
  high?: number;
  low?: number;
  strength?: number;
  trade_time?: string;
  /**
   * 피드가 프레임의 **현지 시각으로** 판정한 세션 코드(국장 `regular|nxt_after…`,
   * 미장 `daytime|premarket|regular|after|closed`). ls-market-feed `sessions_us.go`
   * → `redisbus.go` → 게이트웨이 `marketdata.Quote.SessionCode` → SSE 원문.
   * 미장 세션 축의 1순위 근거다 — 수신 시각이 아니라 체결 시각으로 라벨링된다.
   */
  session_code?: string;
  /** The gateway checked this KRX tick against its trade date's regular window. */
  krx_regular_window?: boolean | null;
  /** 화면용 한글 세션 라벨. 축 판정에는 쓰지 않는다(문구 하나에 로직이 깨진다). */
  session?: string;
  /** `date`/`trade_time` 이 어느 현지 벽시계인지(`Asia/Seoul` | `America/New_York`). */
  tz?: string;
  /** 스냅샷의 현지 거래일 YYYYMMDD — `trade_time` 에는 날짜가 없다. */
  date?: string;
  kor_date?: string;
  kor_time?: string;
  price_basis?: string;
  recv_ts?: number;
  present?: boolean;
};

export type LsQuoteFrameOptions = {
  /** 프레임 코드를 데스크 표기로 맞춘다(국장 A 접두 제거 / 미장 대문자화). */
  normalizeCode: (code: string) => string;
  /**
   * 프레임 자기서술 축 — **프레임 전체를 넘긴다.** 종전에는 `feed_mode` 하나만
   * 넘겨서 미장이 축을 낼 방법이 없었다(미장 프레임도 `feed_mode:"unified"` 를
   * 싣지만 그건 LS 피드 모드일 뿐 거래소 축이 아니다). 미장 축은 시각 창이라
   * `session_code`/`date`+`trade_time` 이 근거이고, 그 필드들은 프레임 안에 있다.
   *
   * 요청 세션에서 축을 찍는 것은 여전히 금지다(규칙 12) — 이 콜백에는 요청
   * 문맥이 들어오지 않는다.
   */
  axisOf: (frame: LsTickFrame) => DeskLiveAxis | null;
  /** Optional source-clock proof. Absence is preserved as null. */
  tradeTsOf?: (frame: LsTickFrame) => number | null;
  /** Optional source-described trading date. Absence is preserved as null. */
  tradingDateOf?: (frame: LsTickFrame) => string | null;
};

/** One subscription lifecycle; only wire identity/clock and request axis are market inputs. */
export function createDeskQuoteStream(
  config: LsQuoteFrameOptions & {
    marketOf?: (ctx: DeskLiveStreamContext) => SessionQuoteMarket | "us";
    /** Wire session token. KR has none; US sends the server-approved session. */
    sessionOf?: (ctx: DeskLiveStreamContext) => string | undefined;
    /** Frame self-description that must match; market rules supply the value. */
    expectedAxisOf?: (ctx: DeskLiveStreamContext) => DeskLiveAxis | null;
  },
): NonNullable<DeskLiveAdapter["openQuoteStream"]> {
  return (ctx, onFrames, onDown, onSnapshot, onStates, onHeartbeat, onDisconnect) => openLsQuoteStream({
    ...config,
    codes: quoteStreamCodes(ctx, config.normalizeCode),
    market: config.marketOf?.(ctx),
    session: config.sessionOf?.(ctx),
    expectedAxis: config.expectedAxisOf?.(ctx) ?? null,
    demand: ctx.deskDemand,
    onSnapshot,
    onStates,
    onFrames,
    onDown,
    onHeartbeat,
    onDisconnect,
  });
}

export function toLsQuoteFrame(
  raw: LsTickFrame,
  opts: LsQuoteFrameOptions,
): DeskLiveQuoteFrame | null {
  if (!raw || raw.present === false) return null;
  const code = opts.normalizeCode(raw.code ?? "");
  const price = Number(raw.price);
  if (!code || !(price > 0)) return null;
  const changeRate = Number.isFinite(raw.change_pct) ? Number(raw.change_pct) : 0;
  // LS `change` 는 부호가 빠져 오는 경우가 있어 change_pct 로 부호를 맞춘다
  // (domestic-ticker-data.normalizeSignedQuoteChange 와 같은 규약).
  let change = Number.isFinite(raw.change) ? Number(raw.change) : 0;
  if (changeRate < 0 && change > 0) change = -change;
  else if (changeRate > 0 && change < 0) change = Math.abs(change);
  const positive = (v: number | undefined) =>
    typeof v === "number" && Number.isFinite(v) && v > 0 ? v : null;
  return {
    code,
    price,
    change,
    changeRate,
    tradeVolume: Number.isFinite(raw.trade_volume) ? Number(raw.trade_volume) : 0,
    accVolume: positive(raw.acc_volume),
    open: positive(raw.open),
    high: positive(raw.high),
    low: positive(raw.low),
    // 미장 프레임에는 `strength` 필드 자체가 없다 — 이 가드가 null 로 남긴다
    // (미장 NBBO 에 체결강도 개념이 없으므로 지어내지 않는다).
    strength:
      typeof raw.strength === "number" && Number.isFinite(raw.strength) ? raw.strength : null,
    // 라벨은 원본 체결시각이다. 미장은 **현지(미 동부)** HHMMSS 가 실려 온다
    // (실측: KST 10:03 프레임의 trade_time="210338") — 로컬 시계로 고치지 않는다.
    tradeTime: frameTimeLabel(raw.trade_time),
    ts: Number.isFinite(raw.recv_ts) ? Number(raw.recv_ts) : Date.now(),
    axis: opts.axisOf(raw),
    tradeTs: opts.tradeTsOf?.(raw) ?? null,
    tradingDate: opts.tradingDateOf?.(raw) ?? null,
    priceBasis:
      typeof raw.price_basis === "string" && raw.price_basis.trim() !== "" && raw.price_basis !== "unknown"
        ? raw.price_basis
        : null,
  };
}

/** Status fields describe different facts and travel together through every event. */
export function streamStates(raw: RealtimeStreamStates, code?: string): DeskRealtimeStates {
  if (raw.states) return raw.states;
  const { subscription_state, data_state } = raw;
  return code && subscription_state && data_state ? { [code]: { subscription_state, data_state } } : {};
}

export function sameRealtimeState(a: DeskRealtimeState | undefined, b: DeskRealtimeState): boolean {
  return a?.subscription_state === b.subscription_state &&
    a.data_state === b.data_state && a.tradeUnconfirmed === b.tradeUnconfirmed;
}

export function openLsQuoteStream(opts: {
  codes: string[];
  market?: SessionQuoteMarket | "us";
  /** Wire session token. KR has none; US sends the server-approved session. */
  session?: string;
  expectedAxis?: DeskLiveAxis | null;
  demand?: DeskStreamDemand;
  onFrames: (frames: DeskLiveQuoteFrame[], syncedAt: string) => void;
  onSnapshot?: (frames: DeskLiveQuoteFrame[]) => void;
  onStates?: (states: DeskRealtimeStates) => void;
  onDown: (error: string) => void;
  /** 파이프 생존 신호 — `hb` 와 본문 프레임마다(데이터 신선도와 별개). */
  onHeartbeat?: () => void;
  /** SSE 첫 `onerror` — 파이프 생존 즉시 해제. */
  onDisconnect?: () => void;
} & LsQuoteFrameOptions): () => void {
  if (opts.codes.length === 0) {
    opts.onDown("구독 종목이 없어 시세 스트림을 열지 않습니다");
    return () => {};
  }
  const codes = new Set(opts.codes);
  const heartbeat = () => opts.onHeartbeat?.();
  const buffer = createFlushBuffer<DeskLiveQuoteFrame>((batch) =>
    opts.onFrames(batch, nowTimeLabel()),
  );
  let lastSeq = 0;
  const unconfirmed = new Set<string>();
  const updateStates = (raw: RealtimeStreamStates, code?: string) => {
    const states = streamStates(raw, code);
    const rows = Object.entries(states).filter(([symbol]) => codes.has(symbol));
    if (rows.length) opts.onStates?.(Object.fromEntries(rows.map(([symbol, state]) =>
      [symbol, unconfirmed.has(symbol) ? { ...state, tradeUnconfirmed: true } : state])));
  };
  const meta = (data: string) => {
    heartbeat();
    try { updateStates(JSON.parse(data)); } catch { /* malformed frame */ }
  };
  const expectedAxis = opts.expectedAxis ?? null;
  const tick = (data: string) => {
    try {
      const raw = JSON.parse(data) as LsTickFrame & RealtimeStreamStates;
      const code = opts.normalizeCode(raw.code ?? "");
      if (!codes.has(code)) return;
      if (raw.seq !== undefined) {
        if (!Number.isSafeInteger(raw.seq) || raw.seq <= lastSeq) return;
        lastSeq = raw.seq;
      }
      const frame = toLsQuoteFrame(raw, opts);
      if (expectedAxis && frame?.axis !== expectedAxis) {
        if (expectedAxis === "J" && raw.feed_mode === "krx" && raw.krx_regular_window !== false) {
          unconfirmed.add(code);
          updateStates(raw, code);
        }
        return;
      }
      if (!frame) return;
      heartbeat();
      unconfirmed.delete(code);
      updateStates(raw, code);
      buffer.push(frame);
    } catch { /* malformed frame */ }
  };
  const close = openDeskSse(realtimeQuoteStreamUrl(opts.codes, opts.market, opts.demand, opts.session), {
    onOpen: () => { lastSeq = 0; },
    onMessage: tick,
    events: {
      hb: heartbeat,
      tick,
      axis: meta,
      subscription: meta,
      snapshot: (data) => {
        heartbeat();
        try {
          const raw = JSON.parse(data) as RealtimeStreamStates & { code: string; quote?: LsTickFrame };
          if (!codes.has(raw.code)) return;
          updateStates(raw, raw.code);
          const frame = raw.quote && toLsQuoteFrame(raw.quote, opts);
          if (frame?.code === raw.code && frame.axis && (!expectedAxis || frame.axis === expectedAxis))
            opts.onSnapshot?.([frame]);
        } catch { /* malformed frame */ }
      },
    },
    onDown: opts.onDown,
    onDisconnect: opts.onDisconnect,
    labels: {
      rejected: "시세 스트림 거절됨 — 폴링으로 복귀",
      retrying: "시세 스트림 재연결 중 — 폴링으로 복귀",
    },
  });
  return () => {
    close();
    buffer.cancel();
  };
}
