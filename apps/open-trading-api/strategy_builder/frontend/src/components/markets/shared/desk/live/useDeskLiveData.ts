"use client";
import { resolveDeskOrderbookStreamSession } from "./orderbook-stream";
import { chartCacheKey, DeskChartProtection, DeskMinuteSource } from "./minute-source";
import { createMinuteAcquisition } from "@/lib/api/minute-control";

import type { DeskOrderCheckResult } from "./types";
import { HistoryBackfillPending } from "./history-backfill";
import { planChartRequest } from "./chart-request";

/**
 * 데스크 라이브 데이터 훅 — 스트림 우선, 폴링은 안전망.
 *
 * 시장(kr/us)에 맞는 어댑터를 골라 도메인별로 **독립적인 effect**를 돌린다.
 * 한 도메인의 실패는 그 도메인의 status 만 `sample` 로 남기고 나머지에
 * 전파되지 않는다 — 페이지는 절대 크래시하지 않는다.
 *
 * ── 반환값이 둘로 나뉜 이유 ────────────────────────────────────────────
 *  - `overlay` (저빈도): 도메인 폴링 산물. identity 는 폴 주기에만 바뀐다.
 *  - `live`    (고빈도): SSE 프레임을 200ms 로 묶은 스냅샷. flush 마다 새 객체.
 * 스트림 값을 `overlay` 에 밀어 넣으면 overlay 를 읽는 **모든** 병합 useMemo 가
 * 초당 5회 무효화된다(체결 테이프가 실제로 그러고 있었다). 그래서 고빈도 값은
 * `live` 로만 흘리고, 무거운 패널은 소비자가 memo 로 막는다.
 * 훅 자체는 여전히 **하나**다 — 도메인별 훅으로 쪼개지 않는다(CLAUDE.md 규칙 14).
 *
 * ⚠️ 한때 여기에 "`live` 를 아직 읽지 않는 소비자"를 위한 **1Hz overlay 미러**가
 * 있었다. 지금은 `DeskPage` 가 `live` 를 직접 읽으므로 미러를 전부 걷어냈다.
 * 되살리지 말 것 — 미러는 (a) 실시간 상한을 1Hz 로 못 박아 호가 사다리가 초당
 * 4.7프레임 중 1건만 화면에 닿게 만들었고, (b) 스트림 값을 세션 폴 산물인
 * `overlay` 에 섞어 세션 탭 전환 가드가 헛돌게 만들었다(규칙 12).
 * 스트림 프레임으로 갱신하는 것은 이제 status 칩(1Hz 스로틀)뿐이다.
 *
 * ── 스트림 vs 폴링 ─────────────────────────────────────────────────────
 * 실시간성은 SSE 가 담당하고, 폴링은 (1) 첫 화면 (2) 재연결 공백 (3) 프록시
 * 버퍼링에 의한 조용한 기아에 대한 안전망이다. 그래서 폴링을 지우지 않고
 * **stale-gate** 로 강등한다: "마지막으로 프레임을 **적용**한 시각"이 신선하면
 * 그 회차를 건너뛴다. 판정 근거가 `onopen` 이 아니라 적용 시각인 이유는,
 * onopen 은 응답 헤더 도착일 뿐이라 본문이 버퍼링되면 열린 채 굶기 때문이다
 * (기존 데스크 useSelectedLiveOrderbook 이 같은 이유로 같은 판정을 쓴다).
 *
 * 상태 훅은 overlay/status/live 세 개로 묶는다(도메인별 useState 파편화 금지).
 * 폴링 콜백은 세션/기간을 ref 로 읽으므로 인터벌 도중 세션이 바뀌어도 다음
 * fetch 부터 즉시 새 문맥을 쓴다.
 * U11 captures monotonic request start before awaiting: reception time alone
 * postponed server midnight when a response crossed the date boundary.
 */

import { clearSharedExecutionReads, getStoredUserId, getStoredTradeMode } from "@/lib/api/client";
// 시험 실행기(desk-stale)가 `new Function(require)` 로 이 모듈을 적재하므로 alias 대신 상대 경로.
import { getOrderReconcileStatus, refreshOrderReconcile } from "../../../../../lib/api/order-reconcile";
import {
  reconcileContextKey,
  reconcileExecutionHeaders,
  reconcileStatusIsNewer,
  reconcileSymbolLock,
  runReconcileCheck,
  type DeskReconcileView,
} from "../order-reconcile-view";

import {
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
  useSyncExternalStore,
} from "react";
import { getWatchBotJob, listWatchBotJobs } from "@/lib/api/watch-bot";
import { getServerWebSessionView, getWebSessionView, subscribeWebSession, webSessionChain, webSessionGeneration } from "@/lib/api/web-session";
import { normalizeDomesticStockCode } from "@/lib/domestic-stock-code";
import { getDeskProductInfo, type DeskProductType } from "@/lib/api/product-info";
import { resolveConfirmedDeskProductType } from "@/lib/desk-product";
import { normalizeOverseasExchangeCode } from "@/lib/overseas-stocks";
import { newDeskEntry, deskEntryReady, settleDeskEntry, acceptDeskEntryDisplay, type DeskEntryState, type DeskEntryDisplay } from "./entry-load";
import { getDeskHistorySeries } from "@/lib/api/desk-history";
import { TodayResponseFence, resetTodayIntraday, lastRecordedIntradayPatch, retainLastIntraday } from "./today-intraday";
import { useAuth, useExecutionBroker } from "@/hooks";
import { chartTicksForBatch } from "./chart-tick-batch";
import { domainScopeSession } from "./market-rules";
import {
  MINUTE_CANDLES_DEEP_LIMIT,
  fetchRealtimeFeedStatus,
  type RealtimeFeedStatus,
  type DeskStreamDemand,
} from "@/lib/api/market";
import type { DeskInstrument, DeskOrder, DeskTrade, MarketId } from "../types";
import { deskLiveAdapterFor } from "./registry";
import { resetDomainsForSessionChange } from "./session-overlay";
import { acceptsApiGeneration, chartRunDecision, formingRenewEligible, responseStillCurrent, usChartCheckIntervalMs } from "./chart-check";
import {
  connectionLostSessionForming,
  expireSessionForming,
  reconcileSessionForming,
  sessionFormingExpiryDelay,
} from "./session-forming";
import { deskPortfolioQuoteCodes } from "./account-live";
import { deriveOrderbookStrength, ladderSpread } from "./orderbook";
import { createTapeReducer, sameRealtimeState } from "./stream";
import { TAPE_SEED_FAILED, enterTapeContext, tapeNoteOf, tapeSeedNote, withTapeNote, type TapeNote, type TapeNotes } from "./recent-trades";
import { quoteLookupErrorFor, useQuoteOnlyStream } from "./useQuoteOnlyStream";
import { loadDeskRelativeStrength, mergeDeskRelativeStrength } from "./relative-strength-source";
import { DESK_HTTP_TIMEOUT_MS, STOCK_INFO_HTTP_TIMEOUT_MS, US_CHART_HTTP_TIMEOUT_MS, deskDomainTimeoutMs, withDeskRequestTimeout } from "./request-timeout";
import type { SessionAuthority } from "@/lib/api/session-authority";
import {
  applySparkSeed,
  emptySparkEntry,
  sparkNoteFor,
  sparkSeedSignature,
  sparkSeries,
  sparkTimes,
  type SparkEntry,
  type SparkBasis,
} from "./spark";
import {
  buildEmptyDeskLiveStatus,
  errorMessage,
  nowTimeLabel,
  type DeskDomainFetcher,
  type DeskDomainPatch,
  type DeskLiveBookSnapshot,
  type DeskLiveBookFrame,
  type DeskLiveContext,
  type DeskLiveDomain,
  type DeskLiveOverlay,
  type DeskLiveQuoteFrame,
  type DeskLiveSession,
  type DeskLiveSnapshot,
  type DeskLiveStatus,
  type DeskLiveTick,
  type DeskRealtimeState,
  type DeskWatchlistInstrument,
  type DeskIntradayHistoryResult,
  type DeskOrderNotice,
  type DeskTickSource,
} from "./types";

const MISSING_DOMAIN_NOTE = "이 시장은 지원하지 않습니다";

/**
 * 스트림 "살아 있음" 판정 창(ms). 이보다 최근에 프레임을 받았으면 폴을 쉰다.
 *  - 시세: 본장 실측 프레임 간격이 종목당 수십 ms 라 3초면 넉넉하다.
 *  - 호가: 기존 데스크 ORDERBOOK_STREAM_FRESHNESS_MS 와 같은 2초.
 */
export const QUOTE_STREAM_FRESHNESS_MS = 3_000;
export const ORDERBOOK_STREAM_FRESHNESS_MS = 2_000;

/**
 * 호가 **파이프** 생존 판정 창(ms) — 위의 데이터 신선도와 다른 질문에 답한다.
 * 2026-11-12: 배지 실시간/보조 조회는 데이터 2초, 이 값은 수신 멎음/단절 구분만.
 *
 * | 질문 | 근거 |
 * | --- | --- |
 * | REST 스냅샷을 떠야 하나 | 데이터 신선도 `bookAt` (2초) |
 * | 스트림이 붙어 있나 | 파이프 생존 `bookPipeAt` (이 값) |
 *
 * 종전에는 하나의 2초 타이머가 둘 다 답했다. 그래서 **마감 후 조용한 종목**은
 * 호가가 8~9초씩 안 움직인다는 이유만으로 `REST 폴백` 배지가 깜빡였다
 * (2026-08-19 16:22 KST 079550 실측: 공백 9초·8초. 같은 시각 `md:feed:status`
 * 는 `connected_shards=23/23 · reconnects=0` — WS 는 완벽히 붙어 있었다).
 *
 * **이 값은 임의의 숫자가 아니라 게이트웨이 하트비트 주기에서 유도된다** —
 * `sseHeartbeatInterval`(5초, `api-gateway-go/handlers/market_redis.go`) × 2 +
 * 여유 2초. 게이트웨이 주기를 바꾸면 여기도 같이 바꿔야 한다. 임계치가 주기보다
 * 짧아지면 정상 스트림이 끊긴 것으로 보인다.
 */
export const ORDERBOOK_PIPE_FRESHNESS_MS = 12_000;

/**
 * 시세 **파이프** 생존 판정 창(ms) — `QUOTE_STREAM_FRESHNESS_MS`(3초, 데이터
 * 신선도)와 다른 질문에 답한다. 값은 호가 파이프와 같은 게이트웨이 하트비트
 * 주기에서 유도한다(`sseHeartbeatInterval` 5초 × 2 + 여유 2초).
 *
 * | 질문 | 근거 |
 * | --- | --- |
 * | 주문가·평가·차트·REST 폴을 멈춰도 되나 | 데이터 신선도 `quoteAt` (3초) |
 * | 시세 스트림이 붙어 있나(연결 배지) | 파이프 생존 `quotePipeAt` (이 값) |
 *
 * 프리마켓은 14종목 합산 체결 공백이 3초를 넘는 구간이 생긴다(12/07 G2 실측:
 * `실시간 연결됨 ↔ 최근 조회` 1~2초 깜빡임). 하트비트는 그 공백에도 파이프
 * 생존을 증명하므로 연결 배지만 이 값으로 판정한다.
 */
export const QUOTE_PIPE_FRESHNESS_MS = ORDERBOOK_PIPE_FRESHNESS_MS;

/** 파이프가 죽어 있는 동안 피드 상태를 다시 묻는 주기(ms). 살아나면 멈춘다. */
const FEED_STATUS_PROBE_MS = 30_000;

/**
 * 스파크라인 백필 재조회 주기(ms). 레코더가 30초 버킷으로 쓰므로 그보다 자주
 * 물으면 **같은 파일을 다시 받을 뿐**이다.
 *
 * 왜 1회로 끝내지 않는가: 시드가 덮는 구간과 지금 사이에 공백이 생기면 곡선이
 * "08:00~10:00 그리고 갑자기 지금"으로 이어져 없던 연속성을 그리게 된다. 라이브
 * 꼬리는 최근 수십 초만 담당하므로 하루의 나머지는 시드가 계속 따라와야 한다.
 * 특히 J/NX 탭은 게이트웨이가 축 불일치로 틱을 흘리지 않아(규칙 12 계약) 이
 * 재조회가 **그 세션의 유일한 동기화 경로**다.
 *
 * 브로커 호출량(규칙 7)에는 영향이 없다 — 레코더가 이미 백그라운드에서 배치로
 * 기록해 둔 당일 파일을 서버가 읽어 주는 것뿐이라 프론트가 부른다고 KIS/LS
 * 호출이 늘지 않는다. 다만 응답이 작지 않아(실측 미장 14종목 1.2MB) 값이 앞으로
 * 나아가지 않는 구간(장 마감·주말)에서는 아래 상한까지 간격을 배로 늘린다.
 */
const SPARK_SEED_POLL_MS = 30_000;
const SPARK_SEED_POLL_MAX_MS = 300_000;

/**
 * "아직 한 번도 안 받아 봤음" 표식. 빈 응답의 지문이 빈 문자열이라 초기값을 그냥
 * `""` 로 두면 **첫 회차부터** 변화 없음으로 읽혀 간격이 곧장 늘어난다(개장 직전에
 * 데스크를 열면 첫 곡선이 그만큼 늦는다). 실제 지문에 절대 나올 수 없는 값을 쓴다.
 */
const NO_SEED_SIGNATURE = "\u0000";

/**
 * 스트림 생사 판정 주기(ms). 프레임이 **끊긴** 것은 이벤트가 아니라 "아무 일도
 * 일어나지 않음"이라 타이머로만 알 수 있다. 화면이 죽은 스냅샷에 갇히지 않도록
 * 이 주기로 신선도를 다시 재고, **값이 바뀔 때만** setState 한다(정상 구간에서는
 * 리렌더가 0회다).
 */
const STREAM_ALIVE_TICK_MS = 500;

/**
 * 시세 폴을 **완전히** 끄지는 않는 이유 — 스트림 프레임에 없는 것들이 있다.
 * 구독 목록(워치리스트)과 선택 종목 타일(시가/고가/저가/누적거래량)은 세션 축이
 * 걸린 값이라 통합 단일 채널 스트림에서 그대로 가져오면 J/NX 탭에 다른 축의
 * 집계가 섞인다(규칙 12). 그래서 스트림이 살아 있어도 이 주기로는 반드시 한 번
 * 폴을 돌린다. 5초 → 15초라 호출량은 1/3 로 준다(규칙 7).
 *
 * 호가에는 이런 예외가 없다(사다리·강도가 전부 스트림에 실린다) — 그쪽은 순수
 * stale-gate 로 스트림이 신선한 동안 REST 호출이 0 이 된다.
 */
const QUOTE_POLL_FLOOR_MS = 15_000;
/** Minimum spacing of F-expiry refreshes (N15-R3-2). */


/**
 * 스트림 프레임으로 **status 칩과 overlay 미러**를 갱신하는 최소 간격(ms).
 * 5Hz setState 는 화면 전체를 흔든다.
 */
const STATUS_THROTTLE_MS = 1_000;

/**
 * 브라우저 visibility 정본. 숨김 전환은 구독 콜백을 즉시 깨워 아래 SSE/WS
 * effect 정리를 실행하고, 복귀 전까지 새 스트림을 열지 않는다.
 */
const HIDDEN_VISIBILITY_STATE: DocumentVisibilityState = "hidden";

function subscribePageVisibility(onStoreChange: () => void): () => void {
  document.addEventListener("visibilitychange", onStoreChange);
  return () => document.removeEventListener("visibilitychange", onStoreChange);
}

function getPageVisibleSnapshot(): boolean {
  return document.visibilityState !== HIDDEN_VISIBILITY_STATE;
}

function getServerPageVisibleSnapshot(): boolean {
  return true;
}

/* ── 틱 버스 ───────────────────────────────────────────────────────────── */

type TickBus = DeskTickSource & { publish: (tick: DeskLiveTick) => void };

/**
 * 차트용 틱 버스 — React 상태가 아니라 순수 pub/sub 이다. identity 가 영원히
 * 고정이라 차트에 prop 으로 내려도 memo 가 깨지지 않고, 구독이 effect 안에서만
 * 일어나므로 틱이 리렌더를 유발하지 않는다.
 */
function createTickBus(): TickBus {
  const listeners = new Set<(tick: DeskLiveTick) => void>();
  let last: DeskLiveTick | null = null;
  return {
    subscribe(listener) {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    getLast: () => last,
    publish(tick) {
      last = tick;
      listeners.forEach((listener) => listener(tick));
    },
  };
}

type LiveState = {
  /** 코드별 스파크라인 계열의 렌더용 스냅샷. */
  sparkByCode: Record<string, number[]>;
  /**
   * 같은 코드·같은 인덱스의 관측 시각(ms). 곡선이 기록 공백을 정직하게 그리려면
   * 값만으로는 안 된다 — 균등 x축에서는 10분 공백이 30초 구간과 같은 폭이 된다.
   */
  sparkTimesByCode: Record<string, number[]>;
  sparkBasisByCode?: Record<string, SparkBasis>;
  book: DeskLiveBookSnapshot | null;
  bookState?: DeskRealtimeState;
  bookSnapshot?: DeskLiveBookFrame;
  tape: DeskTrade[] | null;
  /** 문맥 키(거래소:종목:축)별 마지막 초기 목록 안내. 화면은 현재 키의 안내를 렌더 시점에 고른다. */
  tapeNotes: TapeNotes;
  quoteFrameAt: number;
  bookFrameAt: number;
  bookReceivedOnConnection: boolean;
};

const EMPTY_LIVE_STATE: LiveState = {
  sparkByCode: {},
  sparkTimesByCode: {},
  sparkBasisByCode: {},
  book: null,
  tape: null,
  tapeNotes: {},
  quoteFrameAt: 0,
  bookFrameAt: 0,
  bookReceivedOnConnection: false,
};

/**
 * 누적 Map → 렌더용 스냅샷. Map 자체는 React 상태가 아니라 스스로 렌더를 못
 * 만들고, 렌더 중에 Map 을 읽으면 같은 props 로도 결과가 달라진다(렌더 불순).
 * 그래서 Map 을 쓰는 쪽(스트림 콜백·백필 effect)이 이 스냅샷을 만들어 상태에
 * 실어 준다 — 화면은 상태만 읽는다.
 *
 * 값이 2개 미만인 코드는 **키를 만들지 않는다**. 한 점은 곡선이 아니고, 소비자가
 * "곡선 없음"을 키 부재로 읽게 하려는 것이다(빈 배열은 있음/없음이 헷갈린다).
 */
function snapshotSparkSeries(store: Map<string, SparkEntry>): {
  values: Record<string, number[]>;
  times: Record<string, number[]>;
  basis: Record<string, SparkBasis>;
} {
  const values: Record<string, number[]> = {};
  const times: Record<string, number[]> = {};
  const basis: Record<string, SparkBasis> = {};
  for (const [code, entry] of store) {
    const series = sparkSeries(entry);
    if (series.length < 2) continue;
    values[code] = series;
    basis[code] = { date: entry.date, session: entry.session, sourceNote: entry.sourceNote };
    // 시각은 값과 **길이가 같을 때만** 싣는다. 길이가 어긋난 채로 내보내면
    // 렌더가 엉뚱한 점에 시각을 붙여 없는 공백을 그리게 된다.
    const stamps = sparkTimes(entry);
    if (stamps.length === series.length) times[code] = stamps;
  }
  return { values, times, basis };
}

// `book` 은 **데이터가 흐르나**(폴 게이트), `bookPipe` 는 **연결이 살아 있나**
// (배지). 둘을 갈라 두는 이유는 ORDERBOOK_PIPE_FRESHNESS_MS 주석 참고.
/**
 * 호가 파이프가 죽었을 때 **어디가 죽은 것인지**를 한 줄로 적는다.
 *
 * 끊김에는 성격이 다른 둘이 섞여 있다: LS 피드 자체가 죽은 것과, 피드는 멀쩡한데
 * 이 브라우저의 SSE 만 끊긴 것. 화면에 "연결 끊김"만 뜨면 사용자도 다음 사람도
 * 어느 쪽인지 알 수 없다. `md:feed:status` 의 샤드 수가 그걸 가른다.
 */
function describeFeedStatus(res: RealtimeFeedStatus): string {
  if (!res.configured) return "실시간 시세 미설정";
  if (res.reachable === false) {
    return res.error ? `피드 상태 조회 불가 (${res.error})` : "피드 상태 조회 불가";
  }
  const shards = Number(res.status?.shards);
  const connected = Number(res.status?.connected_shards);
  if (!Number.isFinite(shards) || !Number.isFinite(connected) || shards <= 0) {
    return "실시간 연결 상태 확인 필요";
  }
  return connected >= shards
    ? "실시간 연결이 끊겼습니다"
    : "실시간 연결 일부 끊김";
}

type StreamAlive = { quote: boolean; quotePipe: boolean; book: boolean; bookPipe: boolean };
const DEAD_STREAMS: StreamAlive = { quote: false, quotePipe: false, book: false, bookPipe: false };

/**
 * 체결통보 1건을 주문 목록에 병합한다(orderNo 기준 — 과제 1/5 이 깐 식별자).
 *  - 기존 행: 상태·잔량만 통보 기준으로 갱신하고 `fromNotice` 표식을 남긴다.
 *    가격/수량 원본은 REST 조회가 권위라 유지한다 — 다음 orders 폴이 어차피
 *    전체 목록을 다시 깐다(통보는 폴 사이 15~20초 공백을 메우는 다리다).
 *  - 매칭 없음: 새 행을 **선두에** 추가(통보가 폴보다 먼저 도착한 신규 주문).
 *    통보에는 주문가 구분이 없어 체결가 유무로만 표기하고, 다음 폴이 원주문
 *    기준으로 교정한다(지어내지 않고 아는 값만 싣는다).
 */
export function mergeRetainedOrders(previous: DeskOrder[], incoming: DeskOrder[]): DeskOrder[] {
  return [...incoming, ...previous.filter(row => !incoming.some(next =>
    (row.orderDate && row.orderNo && row.orderDate === next.orderDate && row.orderNo === next.orderNo && row.code === next.code) ||
    JSON.stringify(row) === JSON.stringify(next),
  ))];
}

export function mergeOrderNotice(rows: DeskOrder[], notice: DeskOrderNotice): DeskOrder[] {
  const idx = notice.orderNo && notice.orderDate
    ? rows.findIndex((row) => row.orderNo === notice.orderNo && row.orderDate === notice.orderDate && row.code === notice.code)
    : -1;
  if (idx >= 0) {
    const row = rows[idx];
    // 미체결 수량을 모르는 행: 통보의 주문 수량을 이 통보 체결이 다 채울 때만 「체결」로
    // 확정한다. 앞선 체결을 모르므로 그 밖에는 「부분체결」로 단정하지 않고 기존 상태를 둔다.
    const noticeCompletes = row.openQty == null && notice.orderQty > 0 && notice.fillQty >= notice.orderQty;
    const openQty = notice.isFill
      ? row.openQty != null ? Math.max(0, row.openQty - Math.max(0, notice.fillQty)) : noticeCompletes ? 0 : null
      : row.openQty;
    const status: DeskOrder["status"] = notice.isRejected
      ? "거부"
      : notice.isFill
        ? openQty === 0
          ? "체결"
          : openQty == null ? row.status : "부분체결"
        : row.status;
    const next = [...rows];
    next[idx] = {
      ...row,
      time: notice.fillTime || row.time,
      qty: row.qty ?? (notice.orderQty > 0 ? notice.orderQty : null),
      openQty,
      status,
      fromNotice: true,
    };
    return next;
  }
  const orderQty = Math.max(0, notice.orderQty);
  const openQty = notice.isFill
    ? Math.max(0, orderQty - Math.max(0, notice.fillQty))
    : orderQty;
  return [
    {
      time: notice.fillTime,
      side: notice.side,
      priceType: notice.fillPrice > 0 ? "지정가" : "시장가",
      price: notice.fillPrice > 0 ? notice.fillPrice : null,
      qty: orderQty,
      openQty,
      status: notice.isRejected
        ? "거부"
        : notice.isFill
          ? openQty === 0 && orderQty > 0
            ? "체결"
            : "부분체결"
          : "접수",
      fromNotice: true,
      orderNo: notice.orderNo || undefined,
      orderDate: notice.orderDate,
      code: notice.code,
    },
    ...rows,
  ];
}

function sameBook(previous: DeskLiveBookSnapshot | DeskLiveBookFrame | null | undefined, next: DeskLiveBookSnapshot | DeskLiveBookFrame): boolean {
  if (!previous || previous.scopeKey !== next.scopeKey || previous.clockKey !== next.clockKey ||
      previous.totalAsk !== next.totalAsk || previous.totalBid !== next.totalBid) return false;
  return (["asks", "bids"] as const).every(side => previous[side].length === next[side].length &&
    previous[side].every((level, i) => level.px === next[side][i].px && level.qty === next[side][i].qty));
}

const deskWatchBotScope = () => JSON.stringify([webSessionGeneration(), getStoredUserId(), getStoredTradeMode()]);

export async function loadDeskWatchBotRows(market: MarketId, signal: AbortSignal): Promise<DeskWatchlistInstrument[]> {
  const chain = webSessionChain();
  const scope = deskWatchBotScope();
  const check = () => {
    chain.check();
    signal.throwIfAborted();
    if (scope !== deskWatchBotScope()) throw new DOMException("조회 범위가 변경되었습니다", "AbortError");
  };
  const tiers = await Promise.all((["live-order", "dry-run"] as const).map(async workspace => {
    const summaries = await listWatchBotJobs(workspace).catch(() => []);
    check();
    const details = await Promise.all(summaries.filter(job => job.enabled).map(job =>
      getWatchBotJob(workspace, job.id).catch(() => null)));
    check();
    return details.flatMap(job => {
      if (!job?.config.enabled) return [];
      const botTier = workspace === "live-order" && !job.config.dry_run ? "live" : "dry";
      return job.config.stocks.flatMap((stock): DeskWatchlistInstrument[] => {
        const overseas = normalizeOverseasExchangeCode(stock.exchange) ?? normalizeOverseasExchangeCode(stock.exchange_name);
        const domestic = overseas ? "" : normalizeDomesticStockCode(stock.code);
        const code = market === "kr" ? domestic : overseas ? stock.code.trim().toUpperCase() : "";
        if (!code || code.startsWith("@")) return [];
        return [{
          code, name: stock.name || code, exchange: overseas ?? stock.exchange,
          price: null, rate: null, source: "watch_bot", botTier, quoteDisplayOnly: true,
        }];
      });
    });
  }));
  check();
  return tiers.flat();
}

export function mergeDeskWatchlist(
  market: MarketId, manual: DeskInstrument[] | undefined, bots: readonly DeskWatchlistInstrument[],
): DeskWatchlistInstrument[] | undefined {
  if (!manual && bots.length === 0) return undefined;
  const key = (row: DeskInstrument) => market === "kr" ? row.code : `${row.exchange ?? ""}:${row.code}`;
  const rows = new Map<string, DeskWatchlistInstrument>();
  for (const row of manual ?? []) rows.set(key(row), { ...row, source: "watchlist" });
  for (const bot of bots) {
    const id = key(bot);
    const current = rows.get(id);
    const botTier = current?.botTier === "live" ? "live" : bot.botTier;
    rows.set(id, current && current.source !== "watch_bot"
      ? { ...current, source: "both", botTier }
      : { ...bot, botTier });
  }
  return [...rows.values()];
}

/** Preserve an already displayed valid watchlist quote when a poll returns no price. */
export function preserveValidWatchlistQuotes(
  incoming: DeskLiveOverlay["watchlist"],
  previous: DeskLiveOverlay["watchlist"],
): DeskLiveOverlay["watchlist"] {
  if (!incoming || !previous?.length) return incoming;
  const previousByCode = new Map(previous.map((row) => [row.code, row]));
  return incoming.map((row) => {
    if (row.price != null && Number.isFinite(row.price) && row.price > 0) return row;
    const kept = previousByCode.get(row.code);
    if (!kept || kept.price == null || !Number.isFinite(kept.price) || kept.price <= 0) return row;
    return {
      ...row,
      price: kept.price,
      rate: kept.rate,
      quoteFrame: kept.quoteFrame,
      quoteDisplayOnly: kept.quoteDisplayOnly,
      quoteValidatedAt: kept.quoteValidatedAt,
      ...(kept.quoteLabel ? { quoteLabel: kept.quoteLabel } : {}),
    };
  });
}

export function useDeskLiveData({
  market,
  code,
  exchange,
  session,
  timeframe,
  enabled,
  tab = "chart",
  entryVisible = true,
  minuteIntentAt,
  usAuthority,
  readOnlyProduct = false,
  productPending = false,
  productType,
}: {
  market: MarketId;
  code: string;
  exchange?: string;
  session: DeskLiveSession;
  timeframe: string;
  enabled: boolean;
  tab?: string;
  entryVisible?: boolean;
  minuteIntentAt?: number;
  usAuthority?: Readonly<SessionAuthority>;
  /** 조회 전용 상품군 — 종목별 주식 도메인·context-service 4패널을 전면 차단한다. */
  readOnlyProduct?: boolean;
  /** 상품군 판정 전 — 판정이 끝나기 전에는 주식 전용 보호 호출(chart-cache views)도 열지 않는다. */
  productPending?: boolean;
  /** 상품 정보 단독 조회에 쓸 상품군(URL 직접 진입 추론 포함). */
  productType?: DeskProductType;
}): {
  entry: DeskEntryState;
  reportEntryDisplay: (key: string, kind: "chart" | "quote", data: DeskEntryDisplay) => void;
  overlay: DeskLiveOverlay;
  status: DeskLiveStatus;
  live: DeskLiveSnapshot;
  checkOrders: () => Promise<DeskOrderCheckResult>;
  /** D1·D2 공용 대사 상태(서버 DTO 표시 전용). */
  reconcile: DeskReconcileView;
  /** 종목 정보(개요·공시·리포트) 조회를 처음부터 다시 한다. */
  retryStockInfo: () => void;
  /** 상품군 판정 프로브가 실패했을 때의 오류 문구(성공·미실행이면 null). 잠금은 풀리지 않는다. */
  productProbeError: string | null;
  /** 상품군 판정 프로브를 다시 호출한다. */
  retryProductInfo: () => void;
  retryCandles: () => void;
  selectIntradayHistoryDate: (date: string) => void;
} {
  const adapter = deskLiveAdapterFor(market);
  const rules = adapter.rules;
  const { authenticated, mode, hts_id: realtimeUserId } = useAuth();
  const { provider: executionBroker, profile, selectionRevision, hydrated } = useExecutionBroker();
  const pageVisible = useSyncExternalStore(
    subscribePageVisibility,
    getPageVisibleSnapshot,
    getServerPageVisibleSnapshot,
  );

  const webSession = useSyncExternalStore(subscribeWebSession, getWebSessionView, getServerWebSessionView);
  const botScope = JSON.stringify([market, deskWatchBotScope(), mode, realtimeUserId, executionBroker, webSession.state]);
  const [botList, setBotList] = useState<{ scope: string; rows: DeskWatchlistInstrument[] }>();
  useLayoutEffect(() => {
    if (!enabled || !hydrated || webSession.state !== "authenticated") return;
    const controller = new AbortController();
    let pending = false;
    const read = async () => {
      if (pending || document.hidden) return;
      pending = true;
      try {
        const rows = await loadDeskWatchBotRows(market, controller.signal);
        if (controller.signal.aborted) return;
        setBotList(previous => previous?.scope === botScope && JSON.stringify(previous.rows) === JSON.stringify(rows)
          ? previous : { scope: botScope, rows });
      } catch (error) {
        if (!controller.signal.aborted && !(error instanceof Error && error.name === "AbortError"))
          setBotList({ scope: botScope, rows: [] });
      } finally {
        pending = false;
      }
    };
    void read();
    const timer = window.setInterval(read, 30_000);
    return () => { controller.abort(); window.clearInterval(timer); };
  }, [botScope, enabled, hydrated, market, webSession.state]);

  const [overlay, setOverlay] = useState<DeskLiveOverlay>({});
  const watchlist = useMemo(() => mergeDeskWatchlist(market, overlay.watchlist,
    botList?.scope === botScope ? botList.rows : []), [market, overlay.watchlist, botList, botScope]);
  const auctionRevision = useRef(0);
  /** N15-R3-2: bumps when the server F lifetime ends so D asks for a new snapshot. */
  const [candleRefreshTick, setCandleRefreshTick] = useState(0);
  const pendingChartValidation = useRef<DeskLiveContext["chartValidation"]>(undefined);
  const quoteDisconnectedRef = useRef(false);
  const previousChartContext = useRef<{ code: string; identity: string } | null>(null);
  const lastApiResponse = useRef<{ code: string; generation: number } | null>(null);
  const [status, setStatus] = useState<DeskLiveStatus>(buildEmptyDeskLiveStatus);
  const retryCandles = useCallback(() => {
    setStatus(prev => ({ ...prev, candles: { origin: "sample", loading: true } }));
    setCandleRefreshTick(n => n + 1);
  }, []);
  const [liveState, setLiveState] = useState<LiveState>(EMPTY_LIVE_STATE);
  const [streamAlive, setStreamAlive] = useState<StreamAlive>(DEAD_STREAMS);
  // 파이프가 죽었을 때 그 사유(피드 결손 vs 내 스트림만 끊김). 살아 있으면 null.
  const [bookPipeNote, setBookPipeNote] = useState<string | null>(null);
  // useState 초기화 함수로 만들어 identity 를 마운트 동안 고정한다(렌더 중 ref
  // 쓰기 없이). 이 객체가 그대로 차트로 내려가므로 절대 새로 만들면 안 된다.
  const [ticks] = useState(createTickBus);
  /** 종목·세션·날짜별 저장 기록. 같은 날짜를 다시 누르면 네트워크 호출은 0회다. */
  const [intradayHistoryCache] = useState(
    () => new Map<string, DeskIntradayHistoryResult>(),
  );
  const intradayHistoryRequestRef = useRef(0);
  const intradayHistoryContextRef = useRef("");
  // 시장/종목 전환·토글 오프 시 렌더 중 상태 리셋(파생 상태 리셋 패턴 —
  // 직전 identity 를 state 로 비교). 이전 종목의 라이브 조각이 새 화면에
  // 섞여 보이는 프레임을 없앤다.
  //
  // **구독 목록(watchlist)만은 종목 전환에서 살린다.** 구독 목록은 종목에 딸린
  // 값이 아니라 화면 왼쪽 사이드바 그 자체이고, 시세 스트림의 codes 집합
  // (`streamCodesKey`)도 여기서 뽑는다. 통째로 비우면
  //   (1) 사이드바가 종목을 누를 때마다 스켈레톤으로 깜빡이고,
  //   (2) codes 가 "선택 종목 1개"로 줄어 SSE 가 끊겼다 붙고, ~300ms 뒤 폴이
  //       목록을 복구하면 **두 번째** 재연결이 또 일어난다(그 사이 프레임 유실).
  // 시장 전환·목업 토글에서는 목록 자체가 다른 것이라 그대로 비운다.
  const entryCode = adapter.normalizeCode ? adapter.normalizeCode(code) : code;
  const entryContext = JSON.stringify([market, exchange, entryCode, session, timeframe, enabled]);
  const [entry, setEntry] = useState(() => newDeskEntry(entryContext, 0, entryCode, session, timeframe));
  if (entry.context !== entryContext) setEntry(newDeskEntry(entryContext, entry.generation + 1, entryCode, session, timeframe));
  const entryRef = useRef(entry);
  entryRef.current = entry;
  const reportEntryDisplay = useCallback((key: string, kind: "chart" | "quote", data: DeskEntryDisplay) => {
    setEntry(prev => acceptDeskEntryDisplay(prev, key, kind, data));
  }, []);
  const flowActive = market !== "kr" || (tab === "flow" && pageVisible);
  const [lastFlowActive, setLastFlowActive] = useState(flowActive);
  if (market === "kr" && lastFlowActive !== flowActive) {
    setLastFlowActive(flowActive);
    if (!flowActive) {
      // Only the adapter's existing TTL cache may restore a reopened tab.
      setOverlay(prev => ({ ...prev, flow: undefined, peers: undefined }));
      setStatus(prev => ({ ...prev, flow: { origin: "sample" } }));
    }
  }
  const identity = `${market}:${exchange ?? ""}:${code}:${enabled ? "live" : "off"}`;
  const listIdentity = `${market}:${enabled ? "live" : "off"}`;
  const executionIdentity = JSON.stringify([executionBroker, profile, selectionRevision, hydrated, authenticated, mode, realtimeUserId]);
  const chartIdentity = JSON.stringify([timeframe, rules.candleSession(session, timeframe)]);
  const requestScope = useRef({ identity, executionIdentity, chartIdentity, session, flowActive, minuteIntentAt });
  requestScope.current = { identity, executionIdentity, chartIdentity, session, flowActive, minuteIntentAt };
  const [lastIdentity, setLastIdentity] = useState(identity);
  const [lastListIdentity, setLastListIdentity] = useState(listIdentity);
  const [lastExecutionIdentity, setLastExecutionIdentity] = useState(executionIdentity);
  // D1·D2 공용 대사 상태 — 브로커/프로필/시장 문맥이 바뀌면 이전 문맥 상태를 즉시 보이지 않는다.
  const reconcileContext = reconcileContextKey(executionBroker, profile, market);
  const [reconcileState, setReconcileState] = useState<DeskReconcileView>({
    context_key: reconcileContext, status: null, loading: false, error_label: null,
  });
  const reconcileContextRef = useRef(reconcileContext);
  reconcileContextRef.current = reconcileContext;
  const applyReconcileStatus = useCallback((key: string, status: Parameters<typeof reconcileStatusIsNewer>[0]) => {
    if (!status) return;
    setReconcileState(prev => {
      if (key !== reconcileContextRef.current) return prev;
      if (prev.context_key !== key) return { context_key: key, status, loading: false, error_label: null };
      // 역순 응답 가드 — 구 revision 이 최신 revision 을 덮지 못한다.
      if (!reconcileStatusIsNewer(status, prev.status)) return { ...prev, loading: false };
      return { ...prev, status, loading: false, error_label: null };
    });
  }, []);
  const reconcileView: DeskReconcileView = reconcileState.context_key === reconcileContext
    ? reconcileState
    : { context_key: reconcileContext, status: null, loading: true, error_label: null };
  const [lastChartIdentity, setLastChartIdentity] = useState(chartIdentity);
  /**
   * 사이드바 스파크라인의 코드별 계열 — **백필 시드 + 이 연결의 라이브 꼬리**.
   * 종전에는 등락률을 시드로 쓴 LCG 난수 곡선을 그렸고(가짜), 그걸 지운 뒤에는
   * 스트림 꼬리만 남아 "방금 몇 초"짜리 곡선이었다. 규칙과 병합 규약은 전부
   * `live/spark.ts` 에 있다(두 배열을 왜 나눴는지 포함).
   *
   * 종목 전환에는 유지한다 — 구독 목록 전 종목이 한 연결/한 백필로 들어오므로
   * 화면에 안 보이던 종목도 이미 계열을 갖고 있고, 매 클릭마다 전 종목 곡선이
   * 사라지면 안 된다. 세션·시장 전환에서만 비운다(바로 아래와 세션 리셋 블록).
   */
  const [sparkStore] = useState(() => new Map<string, SparkEntry>());
  /** 곡선이 빈 사유(레코더 미기록·백필 실패). 값을 지어내는 대신 사유를 낸다. */
  const [sparkNote, setSparkNote] = useState<string | null>(null);

  if (lastIdentity !== identity) {
    const keepList = lastListIdentity === listIdentity;
    setLastIdentity(identity);
    setLastListIdentity(listIdentity);
    setOverlay((prev) => (keepList && prev.watchlist ? { watchlist: prev.watchlist, watchlistStatus: prev.watchlistStatus } : {}));
    setStatus(buildEmptyDeskLiveStatus());
    // 스파크라인 스냅샷은 구독 목록과 같은 수명이라 **종목 전환에는 살린다** —
    // 목록 전 종목의 곡선이 매 클릭마다 사라지고 다음 백필(최대 30초)까지 빈 칸이
    // 되면 안 된다. 가격/호가/테이프는 종전대로 비운다(직전 종목 값이 남으면 안 됨).
    // 체결 목록 안내도 문맥 키별 기록이라 같은 수명으로 살린다 — 화면은 현재 키의 안내만 고르므로
    // 직전 종목 안내는 보이지 않고, 같은 종목·축 재진입은 첫 렌더부터 그 안내가 보인다.
    setLiveState((prev) =>
      keepList
        ? {
            ...EMPTY_LIVE_STATE,
            sparkByCode: prev.sparkByCode,
            sparkTimesByCode: prev.sparkTimesByCode,
            sparkBasisByCode: prev.sparkBasisByCode,
            tapeNotes: prev.tapeNotes,
          }
        : EMPTY_LIVE_STATE,
    );
    setStreamAlive(DEAD_STREAMS);
    // 목록이 갈리는 전환(시장·목업 토글)에서는 누적 Map 도 비운다 — 안 그러면
    // 국장 6자리 계열이 미장 화면 메모리에 남는다.
    if (!keepList) {
      sparkStore.clear();
      setSparkNote(null);
    }
  }

  if (lastExecutionIdentity !== executionIdentity) {
    setLastExecutionIdentity(executionIdentity);
    setOverlay((prev) => ({ ...prev, account: undefined, holdings: undefined,
      myPosition: undefined, orders: undefined, orderMeta: undefined, orderHistory: undefined }));
    setStatus((prev) => ({ ...prev, account: { origin: "sample" }, orders: { origin: "sample" } }));
  }
  // 전 주기·국장 선택 축은 서로 다른 봉이다. 미장 전 세션 분봉은
  // candleSession="all"이므로 활성 세션 변화만으로 이력을 지우지 않는다.
  if (lastChartIdentity !== chartIdentity) {
    setLastChartIdentity(chartIdentity);
    setOverlay((prev) => ({ ...prev, candles: undefined, officialCandles: undefined,
      indicators: undefined, rsSeries: undefined, rsNote: undefined, candleAxis: undefined,
      candleAuthority: undefined, persistenceCoverage: undefined,
      deskChart: undefined, sessionFormingBar: undefined, liveBarPolicy: undefined }));
    setStatus((prev) => ({ ...prev, candles: { origin: "sample" } }));
  }

  // 세션 탭 전환 — 고빈도 스냅샷과 **overlay 의 세션 종속 조각**을 함께 비운다.
  // overlay 를 통째로 비우지는 않는다: 세션과 무관한 카드(재무·뉴스·AI 분석·
  // 계좌 …)까지 탭을 누를 때마다 빈 상태로 깜빡이기 때문이다.
  // 비우는 대상은 "그 세션 축에서만 의미가 있는" 값이다(규칙 12):
  //   · asks/bids/orderbookMeta — 호가 사다리와 강도
  //   · tape                    — 체결 행
  //   · tiles                   — 시가/고가/저가/거래량(세션 축 집계)
  //   · hero                    — 현재가/거래량 요약(세션 축 조회)
  //   · intraday                — 당일 3분봉(미장은 세션 창으로 잘린 계열)
  //   · sparkStore              — 사이드바 체결가 꼬리(축별 계열)
  // 봉은 위 chartIdentity가 소유한다. 미장 전 세션 이력은 유지하고,
  // 국장 선택 축의 봉·지표는 새 축 응답 전까지 비운다.
  const [lastSession, setLastSession] = useState(session);
  if (lastSession !== session) {
    setLastSession(session);
    setLiveState(prev => ({ ...EMPTY_LIVE_STATE,
      sparkByCode: prev.sparkByCode, sparkTimesByCode: prev.sparkTimesByCode, sparkBasisByCode:prev.sparkBasisByCode, tapeNotes: prev.tapeNotes }));
    // Last recorded display stays visible until the next response, with its original times.
    // Preserve resets already queued by chart/selection changes in this render.
    setOverlay(prev => resetDomainsForSessionChange(prev, status, rules).overlay);
    setStatus(prev => resetDomainsForSessionChange(overlay, prev, rules).status);
  }

  // 인터벌 콜백이 항상 최신 세션/기간을 읽도록 ref 경유 — ref 갱신은 렌더가
  // 아니라 effect 에서만 한다(react-hooks/refs). 이 effect 가 도메인 effect
  // 들보다 먼저 선언돼 있어 같은 렌더의 재조회보다 항상 앞서 실행된다.
  const sessionRef = useRef(session);
  const timeframeRef = useRef(timeframe);
  const usAuthorityRef = useRef(usAuthority);
  useLayoutEffect(() => {
    sessionRef.current = session;
    timeframeRef.current = timeframe;
    usAuthorityRef.current = usAuthority;
  }, [session, timeframe, usAuthority]);
  const consumedMinuteIntent=useRef<number | undefined>(undefined);
  const minuteSource = useMemo(() => new DeskMinuteSource(market), [market]);
  const [chartProtection] = useState(() => new DeskChartProtection());
  useEffect(() => {
    if (!enabled || !entryVisible || readOnlyProduct || productPending || webSession.state !== "authenticated") return;
    const key = chartCacheKey(market, code, exchange, session, timeframe);
    if (!key) return;
    return chartProtection.open([key]);
  }, [chartProtection, market, code, exchange, session, timeframe, enabled, entryVisible, readOnlyProduct, productPending, webSession.state]);
  const makeCtx = useCallback(
    (): DeskLiveContext => {
      return {
        code,
        exchange,
        minuteSource,
        session: sessionRef.current,
        timeframe: timeframeRef.current,
        // First paint includes a canonical visible window and exact indicator warmup.
        // Earlier bars remain on the existing explicit-to history path.
        candleLimit: planChartRequest({ market, timeframe: timeframeRef.current,
          limit: MINUTE_CANDLES_DEEP_LIMIT,
          width: typeof window === "undefined" ? undefined : window.innerWidth }).limit,
        ...(usAuthorityRef.current ? { usAuthority: usAuthorityRef.current } : {}),
      };
    },
    [code, exchange, market, minuteSource],
  );

  // 스트림 신선도 스탬프 — 실제 데이터 프레임의 수신/적용 시각만 찍는다(onopen 아님).
  // 폴링 stale-gate 의 유일한 근거이고, 리렌더를 유발하면 안 되므로 ref 다.
  //  - quoteAt       : 시세 스트림 프레임 적용 시각(Date.now)
  //  - bookAt        : 호가 SSE 수신 시각(performance.now, 배치 flush 이전)
  //  - bookPipeAt     : 호가 스트림에서 **어떤 프레임이든** 도착한 시각
  //    (하트비트 포함). 호가가 안 움직이는 구간에도 갱신되므로 "연결됐나"의
  //    근거다. bookAt 과 섞으면 조용한 시장이 끊김으로 보인다.
  //  - quotePollAt    : 시세 **폴**이 성공한 시각(QUOTE_POLL_FLOOR_MS 의 기준).
  //    스트림 적용 시각과 반드시 분리해야 한다 — 같은 값을 쓰면 스트림이 살아
  //    있는 동안 바닥 주기가 영원히 갱신돼 폴이 다시는 돌지 않는다.
  const freshRef = useRef({
    quoteAt: 0,
    quotePipeAt: 0,
    quoteFrameSeen: false,
    bookAt: null as number | null,
    bookPipeAt: 0,
    quotePollAt: 0,
  });
  const quoteWatchlistSessionRef = useRef(session);
  const orderbookPollRef = useRef<(() => void) | null>(null);
  const receivedBookRef = useRef<DeskLiveBookSnapshot | null>(null);
  useEffect(() => {
    freshRef.current.bookAt = null;
  }, [makeCtx, session]);
  const statusThrottleRef = useRef({ quoteAt: 0, bookAt: 0, tapeAt: 0 });

  /**
   * 체결통보 WS 실제 연결 상태 — 배지(`orderMeta.noticeConnected`)의 유일한
   * 근거다. ref 인 이유: 값이 orders 폴 apply 시점에도 필요해서(아래 apply 의
   * orderMeta 스탬프) 상태로만 두면 콜백 identity 가 연결 상태에 묶인다.
   */
  const noticeConnectedRef = useRef(false);
  const deskRequestGenerationRef = useRef<string | null>(null);
  const formingForRenewRef = useRef(overlay.sessionFormingBar);
  const hasDisplayedCandlesRef = useRef(false);
  useEffect(() => {
    deskRequestGenerationRef.current = overlay.deskChart?.requestGeneration ?? null;
    formingForRenewRef.current = overlay.sessionFormingBar;
    hasDisplayedCandlesRef.current = !!overlay.candles?.length;
  }, [overlay.deskChart, overlay.sessionFormingBar, overlay.candles]);

  const apply = useCallback((domain: DeskLiveDomain, patch: DeskDomainPatch) => {
    if (domain === "candles" || domain === "quote")
      setEntry(prev => settleDeskEntry(prev, domain, patch));
    if (domain === "candles" && patch.retainOverlay) {
      setStatus((prev) => ({ ...prev, candles: {
        ...prev.candles, syncedAt: nowTimeLabel(), error: patch.partialNote,
      } }));
      return;
    }
    // 여기는 **폴링 전용** 경로다(스트림은 아래 apply* 콜백이 따로 있다).
    if (domain === "quote") freshRef.current.quotePollAt = Date.now();
    let overlayPatch = patch.overlay;
    const observation = overlayPatch.deskChart?.apiObservation;
    if (domain === "candles" && observation) {
      if (!acceptsApiGeneration(lastApiResponse.current, code, observation.request_generation)) return;
      lastApiResponse.current = { code, generation: observation.request_generation };
    }
    // 주문 폴 응답은 WS 연결 상태를 모른다(어댑터가 false 를 지어내지 않도록
    // 필드를 비워 둔다) — 훅이 아는 실제 상태를 여기서 찍는다. 안 찍으면
    // 15초 폴마다 배지가 undefined("대기")로 되돌아간다.
    if (domain === "orders" && overlayPatch.orderMeta) {
      overlayPatch = {
        ...overlayPatch,
        orderMeta: {
          ...overlayPatch.orderMeta,
          noticeConnected: noticeConnectedRef.current,
        },
      };
    }
    // N15-R3-2: the D forming object is replaced wholesale (never merged),
    // late snapshots are rejected by server as_of, other symbols/periods drop.
    const formingContext = { symbol: code, timeframe: timeframeRef.current };
    const replacesForming = domain === "candles" && "sessionFormingBar" in overlayPatch;
    const quoteWatchlistPatch = domain === "quote" && "watchlist" in overlayPatch;
    // Only preserve an earlier valid watchlist quote for the same axis/session.
    const preserveWatchlistQuotes = quoteWatchlistPatch && quoteWatchlistSessionRef.current === sessionRef.current;
    if (quoteWatchlistPatch) quoteWatchlistSessionRef.current = sessionRef.current;
    setOverlay((prev) => ({
      ...prev,
      ...overlayPatch,
      ...(quoteWatchlistPatch ? {
        watchlist: preserveWatchlistQuotes
          ? preserveValidWatchlistQuotes(overlayPatch.watchlist, prev.watchlist)
          : overlayPatch.watchlist,
      } : {}),
      ...(domain === "candles" && overlayPatch.candleAuthority?.acquisition?.state === "finished" &&
          prev.candleAuthority?.acquisition?.acquisition_id === overlayPatch.candleAuthority.acquisition.acquisition_id
        ? {candleAuthority:{...overlayPatch.candleAuthority, timeSlots:prev.candleAuthority.timeSlots}} : {}),
      ...(domain === "orders" && patch.retainOrders ? {
        orders: mergeRetainedOrders(prev.orders ?? [], overlayPatch.orders ?? []),
        orderMeta: overlayPatch.orderMeta ? { ...overlayPatch.orderMeta, syncedAt: prev.orderMeta?.syncedAt ?? overlayPatch.orderMeta.syncedAt } : prev.orderMeta,
      } : {}),
      ...(domain === "candles" && !("officialCandles" in overlayPatch)
        ? { officialCandles: undefined } : {}),

      // 오늘 3분봉 폴과 저장 기록 lazy 조회는 같은 `intraday` 객체의 서로 다른
      // 필드를 채운다. 폴 응답으로 객체를 통째로 교체하면 60초마다 날짜 캐시가
      // 사라지므로 이 도메인만 조각 병합한다.
      ...(domain === "intraday" && overlayPatch.intraday
        ? { intraday: { ...(prev.intraday ?? {}), ...overlayPatch.intraday } }
        : {}),
      ...(replacesForming
        ? {
            sessionFormingBar: reconcileSessionForming(
              prev.sessionFormingBar,
              overlayPatch.sessionFormingBar,
              formingContext,
            ),
          }
        : {}),
    }));
    const flowEmpty = adapter.market === "kr" && domain === "flow" &&
      !Object.values(overlayPatch.flow ?? {}).some(value => Array.isArray(value) ? value.length > 0 : value != null && typeof value === "object") && !overlayPatch.peers?.length;
    const flowError = flowEmpty ? overlayPatch.flow?.marketInvestorUnavailableReason : undefined;
    setStatus((prev) => ({
      ...prev,
      [domain]: {
        ...(adapter.market === "kr" && domain === "flow" ? {
          empty: flowEmpty && !flowError,
        } : {}),
        origin: patch.quoteError || flowError ? "sample" : "live",
        syncedAt: nowTimeLabel(),
        error: patch.quoteError ?? flowError ?? patch.partialNote,
      },
    }));
  }, [code, adapter.market]);

  const fail = useCallback((domain: DeskLiveDomain, error: unknown) => {
    if (domain === "candles" || domain === "quote")
      setEntry(prev => settleDeskEntry(prev, domain));
    // WS 통보 한 건이 뒤따라도 전체 REST 조회의 실패를 동기화 성공으로 바꾸지 않는다.
    if (domain === "orders") setOverlay((prev) => ({
      ...prev,
      orderMeta: prev.orderMeta ? { ...prev.orderMeta,
        pendingStatus: { phase: "failed", reason: errorMessage(error, "미체결 조회 확인 중") },
      } : undefined,
      orderHistory: { phase: "failed", reason: errorMessage(error, "이력 조회 확인 중") },
    }));
    if (domain === "account") setOverlay((prev) => ({
      ...prev,
      account: prev.account ? { ...prev.account, stale: true, staleReason: errorMessage(error, "조회 실패") } : undefined,
      myPosition: prev.myPosition ? { ...prev.myPosition, stale: true } : prev.myPosition,
    }));
    if (domain === "intraday") setOverlay((prev)=>({...prev,intraday:retainLastIntraday(prev.intraday,rules.timeZone)}));
    // N15-R3-2: a failed D poll leaves the F state unknown — show the lost
    // connection and drop the value instead of keeping the last one.
    if (domain === "candles") {
      setOverlay((prev) =>
        prev.sessionFormingBar
          ? { ...prev, sessionFormingBar: connectionLostSessionForming(prev.sessionFormingBar) }
          : prev,
      );
    }
    setStatus((prev) => ({
      ...prev,
      [domain]: {
        ...(domain === "account" ? { syncedAt: prev.account.syncedAt } : {}),
        origin: "sample", error: errorMessage(error, "조회 실패"),
      },
    }));
  }, [rules, adapter.market]);

  /** 체결통보 WS 연결 상태 반영 — 값이 그대로면 setState 를 만들지 않는다. */
  const applyNoticeStatus = useCallback((connected: boolean) => {
    if (noticeConnectedRef.current === connected) return;
    noticeConnectedRef.current = connected;
    // 폴이 이미 깔아 둔 orderMeta 가 있으면 배지를 즉시 갱신하고, 아직 없으면
    // ref 만 남긴다 — 다음 orders 폴의 apply 가 이 값을 찍는다(위 apply 참고).
    setOverlay((prev) =>
      prev.orderMeta
        ? { ...prev, orderMeta: { ...prev.orderMeta, noticeConnected: connected } }
        : prev,
    );
  }, []);

  /**
   * 체결통보 1건 수신 — orders 오버레이에 orderNo 기준 병합(mergeOrderNotice).
   * 통보는 주문 이벤트 빈도라 스로틀 없이 그대로 반영한다(5Hz 시세와 다르다).
   * 아직 폴 응답이 없으면 통보 행 하나가 목업을 대체한다 — 실데이터 우선.
   */
  const applyOrderNotice = useCallback((notice: DeskOrderNotice) => {
    setOverlay((prev) => ({
      ...prev,
      orders: mergeOrderNotice(prev.orders ?? [], notice),
    }));
    setStatus((prev) => ({
      ...prev,
      orders: { origin: "live", syncedAt: nowTimeLabel(), error: prev.orders.error },
    }));
  }, []);

  /**
   * 도메인 하나의 즉시 실행 + 폴링을 시작하고 정리 함수를 돌려준다.
   * 각 effect 가 이 러너 하나만 갖는다 — 도메인별 독립 폴링의 실체.
   *
   * `shouldSkip` 은 **인터벌 반복분에만** 적용된다. 최초 1회(콜드스타트)와
   * 종목/세션 전환 직후 첫 회는 항상 실행한다 — 문맥이 바뀐 뒤에는 직전
   * 스트림의 신선도를 신뢰할 수 없기 때문이다. 단, hidden은 모든 도메인과
   * 최초 회차에도 우선한다. 건너뛴 회차는 visibility 복귀 시 stale-gate와
   * 무관하게 즉시 1회 보충한다.
   */
  const runDomain = useCallback(
    (
      domain: DeskLiveDomain,
      fetcher: DeskDomainFetcher | undefined,
      shouldSkip?: () => boolean,
    ): (() => void) => {
      if (!fetcher) return () => {};
      let cancelled = false;
      let inFlight = false;
      const chartRetryDelays = [5_000, 15_000, 45_000];
      let chartRetryCount = 0;
      let chartRetryTimer: number | null = null;
      let chartFailure: unknown = null;
      let partialFailureNotice: string | undefined;
      const clearChartRetry = () => {
        if (chartRetryTimer != null) window.clearTimeout(chartRetryTimer);
        chartRetryTimer = null;
      };
      let primed = false;
      let skippedHidden = false;
      const todayMode = domain === "intraday" && adapter.rules.intradayTodayMode;
      const todayFence = new TodayResponseFence();
      let midnightTimer: number | null = null;
      let backfillTimer: number | null = null;
      let backfillDeadlineTimer: number | null = null;
      let backfillStopped = false;
      const clearBackfill = () => {
        if (backfillTimer != null) window.clearTimeout(backfillTimer);
        if (backfillDeadlineTimer != null) window.clearTimeout(backfillDeadlineTimer);
        backfillTimer = backfillDeadlineTimer = null;
      };
      let midnightRetryIssued = false;
      let requestGeneration = 0;
      // 이 도메인이 살아 있는 동안의 요청 수명. 정리 시점에 abort 해서 **버릴
      // 응답을 네트워크에서도 끊는다** — context-service 기업정보 패널처럼 콜드
      // 빌드가 6~17초인 소스에서는 결과만 버리는 것으로 부족하다. 신호를 읽지
      // 않는 fetcher 에게는 아무 영향이 없다.
      //
      // 이 signal 은 "이 도메인이 아직 결과를 원하는가"만 뜻한다. 여러 도메인이
      // 같은 응답을 공유하는 context 패널에서는 `live/context-panel.ts` 가
      // refcount 로 받아, **마지막 소비자가 떠날 때만** 실제 요청을 끊는다 —
      // 한 도메인의 정리가 남의 조회를 죽이지 않게 하기 위해서다.
      const controller = new AbortController();
      const scope = requestScope.current;
      const scopeCurrent = () => {
        const current = requestScope.current;
        const sessionScoped = adapter.rules.sessionDomains.includes(domain);
        return scope.identity === current.identity &&
          (domain !== "flow" || adapter.market !== "kr" || (scope.flowActive && current.flowActive)) &&
          (!sessionScoped || scope.session === current.session) &&
          (domain !== "candles" || scope.chartIdentity === current.chartIdentity) &&
          (!(domain === "account" || domain === "orders") || scope.executionIdentity === current.executionIdentity);
      };
      const mainSourceContext = domain === "candles" ? makeCtx() : undefined;
      const stopMinuteSource = mainSourceContext ? mainSourceContext.minuteSource?.activate(mainSourceContext) : undefined;
      const responseSession = (context: DeskLiveContext) => domainScopeSession(adapter.rules, domain, context);
      const run = async (force = false, trigger: "initial" | "interval" | "visibility" | "renew" = "initial") => {
        if (cancelled || backfillStopped) return;
        if (document.visibilityState === HIDDEN_VISIBILITY_STATE) {
          skippedHidden = true;
          return;
        }
        // 복귀 이벤트가 진행 중인 요청과 겹치면 표시를 유지한다. 그 요청의
        // finally가 아래에서 보충 회차를 이어 받아 유실하지 않는다.
        if (inFlight) { if (force && todayMode) skippedHidden = true; return; }
        if (domain === "candles" && chartRetryTimer != null && (trigger === "interval" || trigger === "renew")) return;
        if (domain === "candles" && trigger === "visibility" && chartFailure) {
          clearChartRetry();
          if (chartRetryCount < chartRetryDelays.length) chartRetryCount += 1;
        }
        if (backfillTimer != null) { window.clearTimeout(backfillTimer); backfillTimer = null; }
        if (!force && primed && shouldSkip?.()) return;
        skippedHidden = false;
        primed = true;
        inFlight = true;
        const context = makeCtx();
        let partialApplied = false;
        if (domain === "candles" && adapter.periodicChartCheck) {
          const identity = context.usAuthority?.authority_generation ?? context.usAuthority?.state ?? "unknown";
          const previous = previousChartContext.current;
          if (previous?.code === context.code && previous.identity !== identity) pendingChartValidation.current = "session_transition";
          const decision = chartRunDecision({
            hidden: false, inFlight: false, trigger,
            pending: pendingChartValidation.current,
            periodicEnabled: adapter.periodicChartCheck === true,
          });
          if (decision.run) {
            context.chartValidation = decision.validation;
            context.formingRenew = decision.formingRenew &&
              formingRenewEligible(formingForRenewRef.current, context.timeframe);
          }
          previousChartContext.current = { code: context.code, identity };
          pendingChartValidation.current = undefined;
        }
        if (domain === "candles") {
          context.hasDisplayedCandles = hasDisplayedCandlesRef.current;
          if (!context.hasDisplayedCandles && context.chartValidation === "periodic") context.chartValidation = undefined;
        }
        const generation = ++requestGeneration;
        const requestedAt = performance.now();
        if (adapter.market === "kr" && domain === "intraday") context.minuteStartedAt=requestedAt;
        if (domain === "candles" && /^\d+m$/.test(context.timeframe)) {
          const intent=scope.minuteIntentAt;
          context.minuteStartedAt=intent!=null && intent>0 && intent!==consumedMinuteIntent.current ? intent : requestedAt;
          consumedMinuteIntent.current=intent;
        }
        const requestedAuctionRevision = domain === "orderbook" ? auctionRevision.current : 0;
        if (domain === "orderbook" && adapter.fetchAuction) {
          void adapter.fetchAuction({ ...context, signal: controller.signal }).then((patch) => {
            const current = makeCtx();
            if (cancelled || !scopeCurrent() || controller.signal.aborted || generation !== requestGeneration ||
                context.code !== current.code || context.session !== current.session ||
                requestedAuctionRevision !== auctionRevision.current) return;
            // Apply only the independent indication, even if the book request fails.
            setOverlay((prev) => ({ ...prev, auction: patch.overlay.auction ?? null }));
          }).catch(() => { /* The adapter returns an empty indication on lookup failure. */ });
        }
        try {
          const minuteStartedAt = (domain === "candles" && !context.chartValidation) || (adapter.market === "kr" && domain === "intraday")
            ? context.minuteStartedAt : undefined;
          const pageCurrent = (signal: AbortSignal) => {
            const current = makeCtx();
            return scopeCurrent() && !signal.aborted && responseStillCurrent(
              {code:context.code,session:responseSession(context),generation},
              {code:current.code,session:responseSession(current),generation:requestGeneration}, cancelled);
          };
          const discardMinute = (): DeskDomainPatch => {
            context.minuteAcquisition?.cancel();
            return {overlay:{}, retainOverlay:true};
          };
          const finalizeIntraday = async (initial: DeskDomainPatch, signal: AbortSignal) => {
            let patch = lastRecordedIntradayPatch(initial,[],adapter.rules.timeZone);
            if (!patch.overlay.intraday?.points?.length && adapter.fetchSparkSeed) {
              const recorded = await adapter.fetchSparkSeed({...context,signal,codes:[context.code]});
              const seed = recorded.seeds[context.code];
              if (seed) {
                const rows = await getDeskHistorySeries({code:context.code,market:adapter.market,session:context.session,exchange:context.exchange,timeframe:"3m",before:seed.endTs/1000+180,beforeTradingDate:seed.date},{signal});
                patch = lastRecordedIntradayPatch(patch,rows.officialCandles,adapter.rules.timeZone);
              }
            }
            return patch;
          };
          const patchAcquisition = (patch: DeskDomainPatch) => patch.acquisition ?? patch.overlay.candleAuthority?.acquisition;
          const read = async () => {
            if (minuteStartedAt != null) {
              context.minuteAcquisition = createMinuteAcquisition(controller.signal, minuteStartedAt, generation);
              let currentPatch = await withDeskRequestTimeout(controller.signal, signal => fetcher({...context, signal}),
                Math.max(0, DESK_HTTP_TIMEOUT_MS - (performance.now() - minuteStartedAt)));
              let pages = 1;
              while (patchAcquisition(currentPatch)?.state === "partial") {
                if (!pageCurrent(controller.signal)) return discardMinute();
                const hasRows = !!currentPatch.overlay.candles?.length;
                partialApplied = partialApplied || hasRows;
                if (hasRows) apply(domain, chartFailure
                  ? { ...currentPatch, partialNote: errorMessage(chartFailure, "조회 실패") } : currentPatch);
                if (pages === 128) throw new Error("과거 봉 조회 쪽수 한도 초과");
                currentPatch = await withDeskRequestTimeout(controller.signal, async signal => {
                  // Give React a paint before each continuation, including empty partials.
                  await new Promise<void>(resolve => window.requestAnimationFrame(() => window.requestAnimationFrame(() => resolve())));
                  if (!pageCurrent(signal)) return discardMinute();
                  return fetcher({...context, signal});
                }, DESK_HTTP_TIMEOUT_MS);
                pages++;
              }
              if (domain === "intraday" && !currentPatch.retainOverlay) {
                currentPatch = await withDeskRequestTimeout(controller.signal,
                  signal => finalizeIntraday(currentPatch, signal), DESK_HTTP_TIMEOUT_MS);
              }
              return currentPatch;
            }
            return withDeskRequestTimeout(controller.signal, async signal => {
              const initial = await fetcher({...context, signal});
              return domain === "intraday" ? finalizeIntraday(initial, signal) : initial;
            }, deskDomainTimeoutMs(adapter.market, domain));
          };
          let patch = await (domain === "candles" && context.minuteSource ? context.minuteSource.trackMain(context, read) : read());
          if (domain === "orderbook" && patch.overlay.orderbookMeta) {
            const meta = patch.overlay.orderbookMeta;
            const native = receivedBookRef.current;
            patch = { ...patch, overlay: { ...patch.overlay, orderbookMeta: {
              ...meta, streamEvidence: native?.scopeKey === meta.scopeKey ? native ?? undefined : undefined,
            } } };
          }
          const current = makeCtx();
          if (controller.signal.aborted || !scopeCurrent() || !responseStillCurrent(
            { code: context.code, session: responseSession(context), generation },
            { code: current.code, session: responseSession(current), generation: requestGeneration },
            cancelled,
          )) return;
          if (todayMode && patch.overlay.intraday?.today && patch.overlay.intraday.today.status !== "last_recorded") {
            const today = patch.overlay.intraday.today;
            if (!todayFence.accept(today.asOf, today.tradingDate, performance.now(), requestedAt)) {
              if (todayFence.delay(performance.now()) === Infinity) {
                setOverlay(prev=>({...prev,intraday:retainLastIntraday(prev.intraday,adapter.rules.timeZone)}));
                if (!midnightRetryIssued) { midnightRetryIssued = true; skippedHidden = true; }
              }
              return;
            }
            midnightRetryIssued = false;
            if (midnightTimer != null) window.clearTimeout(midnightTimer);
            midnightTimer = window.setTimeout(() => {
              if (cancelled) return;
              todayFence.expire(performance.now());
              setOverlay(prev=>({...prev,intraday:retainLastIntraday(prev.intraday,adapter.rules.timeZone)}));
              void run(true, "visibility");
            }, todayFence.delay(performance.now()));
          }
          clearBackfill();
          const acquisition = patch.overlay.candleAuthority?.acquisition;
          const failedChart = domain === "candles" && (acquisition?.state === "failed" || acquisition?.state === "expired" ||
            patch.overlay.candleAuthority?.providerErrorClass === "query_failed");
          if (failedChart && patch.overlay.candleAuthority?.providerFailureReason?.startsWith("일부만 받음")) {
            partialFailureNotice ??= patch.overlay.candleAuthority.providerFailureReason;
            const notice = partialFailureNotice.replace(/다시 조회$/, chartRetryCount < chartRetryDelays.length ? "다시 받는 중" : "다시 조회");
            patch.overlay.candleAuthority = {...patch.overlay.candleAuthority,providerFailureReason:notice};
            patch.partialNote = notice;
            chartFailure = new Error(notice);
          }
          if (failedChart) chartFailure ??= new Error(patch.partialNote || "차트 조회 실패");
          if (failedChart && partialApplied && !patch.overlay.candles?.length) {
            patch = { ...patch, retainOverlay: true };
            if (acquisition) setOverlay(prev => prev.candleAuthority?.acquisition?.acquisition_id !== acquisition.acquisition_id ? prev : ({...prev,
              candleAuthority:{...prev.candleAuthority, acquisition, providerFailureReason: errorMessage(chartFailure, "조회 실패")},
            }));
          }
          if (domain === "candles" && !patch.retainOverlay && !failedChart) {
            clearChartRetry(); chartRetryCount = 0; chartFailure = null; partialFailureNotice = undefined;
          }
          apply(domain, domain === "candles" && chartFailure
            ? { ...patch, partialNote: errorMessage(chartFailure, "조회 실패") } : patch);
          if (failedChart) throw chartFailure; // Keep received rows, then retry the failed read.
          if (domain === "candles" && adapter.fetchRelativeStrength &&
              patch.overlay.candles?.length && !/^\d+m$/.test(context.timeframe)) {
            const rsCurrent = () => {
              const current = makeCtx();
              return scopeCurrent() && !controller.signal.aborted && responseStillCurrent(
                { code: context.code, session: context.session, generation },
                { code: current.code, session: current.session, generation: requestGeneration },
                cancelled,
              ) && context.timeframe === current.timeframe;
            };
            void loadDeskRelativeStrength(adapter.fetchRelativeStrength,
              { ...context, signal: controller.signal }, patch.overlay.candles,
              DESK_HTTP_TIMEOUT_MS - (performance.now() - requestedAt), rsCurrent,
            ).then((rs) => {
              if (!rs || !rsCurrent()) return;
              // No apply(candles): retain candles/MA, authority, entry and chart diagnostics.
              setOverlay(prev => rsCurrent() ? mergeDeskRelativeStrength(prev, rs) : prev);
            }).catch(() => { /* Auxiliary rejection must never fail the candles domain. */ });
          }
        } catch (error) {
          const current = makeCtx();
          if (scopeCurrent() && !controller.signal.aborted && responseStillCurrent(
            { code: context.code, session: responseSession(context), generation },
            { code: current.code, session: responseSession(current), generation: requestGeneration },
            cancelled,
          )) {
            if ((domain === "candles" || domain === "intraday") && error instanceof HistoryBackfillPending) {
              if (domain === "candles") setEntry(prev => ({ ...prev, chart: "backfill" }));
              setStatus(prev => ({ ...prev, [domain]: {
                origin: "sample", loading: true, loadingNote: error.message,
              } }));
              if (backfillDeadlineTimer == null) {
                backfillDeadlineTimer = window.setTimeout(() => {
                  if (cancelled || !scopeCurrent()) return;
                  backfillStopped = true;
                  clearBackfill();
                  controller.abort();
                  fail(domain, new Error("과거 봉 조회가 60초 안에 끝나지 않았습니다. 다시 시도해 주세요."));
                }, Math.max(0, 60_000 - (performance.now() - requestedAt)));
              }
              backfillTimer = window.setTimeout(() => { void run(true); }, 1_000);
            } else if (domain === "candles" && (context.chartValidation === "periodic" || context.formingRenew)) {
              chartFailure ??= error;
              setStatus((prev) => ({ ...prev, candles: {
                ...prev.candles,
                error: errorMessage(chartFailure, "조회 실패"),
              } }));
            } else {
              clearBackfill();
              if (domain === "candles") chartFailure ??= error;
              fail(domain, domain === "candles" ? chartFailure : error);
              if (domain === "candles" && partialApplied) setOverlay(prev => prev.candleAuthority?.acquisition?.state !== "partial" ? prev : ({...prev,
                candleAuthority:{...prev.candleAuthority, acquisition:{...prev.candleAuthority.acquisition, state:"failed", continuation:null},
                  providerFailureReason: errorMessage(chartFailure, "조회 실패")},
              }));
            }
          }
          if (domain === "candles" && chartFailure && chartRetryTimer == null && chartRetryCount < chartRetryDelays.length && scopeCurrent()) {
            chartRetryTimer = window.setTimeout(() => {
              chartRetryTimer = null;
              if (cancelled || !scopeCurrent()) return;
              if (document.visibilityState === HIDDEN_VISIBILITY_STATE) { skippedHidden = true; return; }
              chartRetryCount += 1;
              void run(true);
            }, chartRetryDelays[chartRetryCount]);
          }
        } finally {
          context.minuteAcquisition?.cancel();
          inFlight = false;
          if (
            !cancelled &&
            skippedHidden &&
            document.visibilityState !== HIDDEN_VISIBILITY_STATE
          ) {
            void run(true, "visibility");
          }
        }
      };
      // 공백 타이머도 같은 러너를 사용하므로 진행 중인 폴은 중복되지 않는다.
      const pollOrderbook = () => { void run(true); };
      if (domain === "orderbook") orderbookPollRef.current = pollOrderbook;
      const followedSource = domain === "intraday" && adapter.market === "kr" ? makeCtx().minuteSource : undefined;
      const stopFollowing = followedSource?.observeMain(() => { void run(true); });
      void run();
      const intervalMs = adapter.intervals[domain];
      const intervalId =
        intervalMs != null ? window.setInterval(() => {
          if (!followedSource?.followsMain(makeCtx())) void run(false, "interval");
        },
          domain === "candles" && adapter.periodicChartCheck ? usChartCheckIntervalMs() : intervalMs) : null;
      const renewId = domain === "candles" && adapter.periodicChartCheck
        ? window.setInterval(() => {
            if (formingRenewEligible(formingForRenewRef.current, timeframeRef.current))
              void run(false, "renew");
          }, 20_000)
        : null;
      const onVisibility = () => {
        if (
          document.visibilityState !== HIDDEN_VISIBILITY_STATE &&
          (skippedHidden || todayMode)
        ) {
          void run(true, "visibility");
        }
      };
      const onOnline = () => { if (todayMode) void run(true); };
      window.addEventListener("online", onOnline);
      document.addEventListener("visibilitychange", onVisibility);
      return () => {
        clearBackfill(); clearChartRetry(); stopMinuteSource?.(); stopFollowing?.();
        cancelled = true;
        if (domain === "orderbook" && orderbookPollRef.current === pollOrderbook) {
          orderbookPollRef.current = null;
        }
        if (intervalId != null) window.clearInterval(intervalId);
        if (renewId != null) window.clearInterval(renewId);
        if (midnightTimer != null) window.clearTimeout(midnightTimer);
        requestGeneration += 1;
        window.removeEventListener("online", onOnline);
        document.removeEventListener("visibilitychange", onVisibility);
        controller.abort();
      };
    },
    [adapter, apply, fail, makeCtx],
  );

  // 정식 경로는 초기 선택 종목이 비어 있다. 시세 도메인이 먼저 워치리스트를
  // 받아야 페이지가 첫 종목을 선택할 수 있으므로 quote만 빈 code에서도 돈다.
  const quoteReady = enabled;
  const ready = enabled && code.length > 0;
  // 조회 전용 상품은 종목별 주식 도메인(hero·candles·orderbook·intraday·technical·
  // flow·news·community·financials·agents·spark seed·orderbook stream)을 전면 차단한다.
  const equityReady = ready && !readOnlyProduct;
  const historySession = rules.historySession(session);
  const candleSession = rules.candleSession(session, timeframe);
  // 스트림 연결 여부의 단일 상수. false로 바뀌는 렌더에서 모든 SSE와 체결통보
  // WS effect cleanup이 즉시 실행되고, true 복귀 렌더에서 같은 문맥으로 재연결된다.
  const streamReady = ready && pageVisible;
  const orderbookStreamSession = resolveDeskOrderbookStreamSession(market, session, usAuthority);
  const orderbookStreamReady = !readOnlyProduct && streamReady && Boolean(adapter.openOrderbookStream) && orderbookStreamSession != null;
  // 세션·종목·스트림 가용성이 바뀌면 시세 파이프 생존 스탬프를 깨끗이 지운다.
  // 주간거래·휴장·세션 전환에서 이전 세션의 파이프 생존이 새 세션 연결 배지로
  // 새면 안 된다. 데이터 신선도(`quote`)/파이프(`quotePipe`) 둘 다 즉시 false.
  useLayoutEffect(() => {
    freshRef.current.quoteAt = 0;
    freshRef.current.quotePipeAt = 0;
    freshRef.current.quoteFrameSeen = false;
    setStreamAlive(prev => prev.quote || prev.quotePipe ? { ...prev, quote: false, quotePipe: false } : prev);
  }, [identity, session, streamReady]);
  const flowReady = equityReady && flowActive;
  // The selected today panel owns an independent read. A hidden chart cannot
  // acknowledge display while this tab is open; waiting for it strands loading.
  const intradayReady = equityReady && entryVisible && pageVisible &&
    (tab === "intraday" || (entry.context === entryContext && deskEntryReady(entry)));

  // Bound the initial prerequisites, including a successful response not adopted by the display.
  // Polls and display acknowledgements must not restart this selection's 20-second clock.
  useEffect(() => {
    if (!equityReady || !entryVisible) return;
    const key = entry.key;
    const timer = window.setTimeout(() => {
      const current = entryRef.current;
      if (current.key !== key || deskEntryReady(current)) return;
      const chartPending = current.chart !== "done" && current.chart !== "backfill" && !current.chartApplied;
      const quotePending = current.quote !== "done" && !current.quoteAdopted;
      setEntry(prev => prev.key === key ? { ...prev,
        ...(chartPending ? { chart: "done" as const } : {}),
        ...(quotePending ? { quote: "done" as const } : {}),
      } : prev);
      setStatus(prev => ({ ...prev,
        ...(chartPending ? { candles: { origin: "sample" as const, error: "차트 조회 실패" } } : {}),
        ...(quotePending ? { quote: { origin: "sample" as const, error: "시세 조회 실패" } } : {}),
      }));
    }, DESK_HTTP_TIMEOUT_MS);
    return () => window.clearTimeout(timer);
  }, [market, equityReady, entryVisible, entry.key]);
  // 계좌·주문은 사용자가 인증된 상태로 실제 데스크를 보고 있을 때만 폴링한다.
  // 숨은 페이지·로그아웃·비활성 feed에서 KIS 계좌 API를 무조건 깨우지 않는다.
  const executionReady = ready && pageVisible && authenticated;

  /**
   * 배경 대사 폴링 — 시작 때마다 기존 행/숫자를 지우지 않는다. 문맥별로만
   * 적용하고, 응답 역전은 revision 가드로 막는다. 브라우저 시계로 잠금을
   * 확정·해제하지 않는다.
   */
  const readReconcileStatus = useCallback(async (signal?: AbortSignal) => {
    const key = reconcileContextRef.current;
    const options = {
      headers: reconcileExecutionHeaders(executionBroker, profile),
      ...(signal ? { signal } : {}),
    };
    try {
      const status = await getOrderReconcileStatus(market, options);
      applyReconcileStatus(key, status);
    } catch {
      if (key !== reconcileContextRef.current) return;
      setReconcileState(prev => prev.context_key === key
        ? { ...prev, loading: false, error_label: "대사 상태를 확인하지 못했습니다" }
        : prev);
    }
  }, [market, executionBroker, profile, applyReconcileStatus]);

  useEffect(() => {
    if (!executionReady) return;
    const controller = new AbortController();
    void readReconcileStatus(controller.signal);
    const timer = window.setInterval(() => {
      if (pageVisible) void readReconcileStatus();
    }, 15_000);
    return () => { controller.abort(); window.clearInterval(timer); };
  }, [executionReady, reconcileContext, market, pageVisible, readReconcileStatus]);

  /**
   * 「주문 내역 확인」의 서버 경계. 읽기 전용 대사 1회 + 상태 조회를 함께 하고,
   * 서버에 잠금/연결 정지가 남아 있으면 주문 GET 200 만으로 로컬 잠금을 풀지 않는다(D1).
   */
  const checkServerReconcile = useCallback(async (symbol: string): Promise<"locked" | "clear" | "unavailable"> => {
    const key = reconcileContextRef.current;
    // 갱신 → 상태 읽기는 순차다. 병렬이면 갱신 전 구 상태로 잠금을 풀 수 있다.
    const status = await runReconcileCheck(
      market,
      { headers: reconcileExecutionHeaders(executionBroker, profile) },
      { refresh: refreshOrderReconcile, status: getOrderReconcileStatus },
    );
    if (!status) return "unavailable";
    applyReconcileStatus(key, status);
    if (status.connection_halt?.halted) return "locked";
    if (reconcileSymbolLock(status, symbol)) return "locked";
    return "clear";
  }, [market, executionBroker, profile, applyReconcileStatus]);

  // Also bound slots whose request cannot start (e.g. no selected symbol after
  // a list failure, or an unauthenticated account). Successful replies recover
  // normally; a poll or authority refresh does not reset this display deadline.
  useEffect(() => {
    if (!enabled) return;
    const limits = [DESK_HTTP_TIMEOUT_MS, US_CHART_HTTP_TIMEOUT_MS, STOCK_INFO_HTTP_TIMEOUT_MS];
    const timers = limits.map(limit => window.setTimeout(() => setStatus(prev => {
      const next = { ...prev };
      for (const domain of Object.keys(next) as DeskLiveDomain[]) {
        // The server confirmed an active backfill; its next read owns a fresh timeout.
        if (domain === "candles" && next[domain].loading) continue;
        // 체결은 HTTP 조회가 아닌 이벤트 대기다. 장후·무거래의 침묵은 실패가
        // 아니며, 실제 연결 장애는 handleQuoteDown이 별도로 반영한다.
        if (domain === "tape" || domain === "flow" || domain === "intraday") continue;
        if (deskDomainTimeoutMs(market, domain) === limit && next[domain].origin !== "live" && !next[domain].error) {
          // 이 화면은 웹 로그인 뒤에만 열린다. 여기의 미인증은 증권사 인증이다.
          next[domain] = { origin: "sample", error: domain === "account" && !authenticated
            ? "증권사 인증 전이라 계좌를 불러오지 못했습니다. 설정의 시세 인증을 눌러 주세요."
            : "응답이 늦어지고 있습니다. 잠시 후 다시 시도해 주세요." };
        }
      }
      return next;
    }), limit));
    return () => timers.forEach(timer => window.clearTimeout(timer));
  }, [market, code, enabled, authenticated]);

  /**
   * 스트림 생사 하트비트. 프레임이 **끊긴 것**은 이벤트가 아니라 "아무 일도
   * 일어나지 않음"이라 타이머로만 알 수 있다.
   *
   * 이 값이 있어야 소비자가 렌더에서 벽시계를 읽지 않고도 (a) 스트림 값을 폴
   * 값보다 우선할지, (b) `WS 실시간 / REST 폴백` 배지를 무엇으로 그릴지 정할 수
   * 있다 — `Date.now()` 를 렌더에서 부르면 같은 props 로도 결과가 달라진다
   * (react-hooks/purity). 판정 근거는 여기서도 **프레임을 적용한 시각**이지
   * onopen 이 아니다.
   *
   * 값이 그대로면 같은 객체를 돌려주므로 정상 구간에서는 리렌더가 0회다.
   */
  useEffect(() => {
    if (!streamReady) return;
    const id = window.setInterval(() => {
      const now = Date.now();
      const quote = now - freshRef.current.quoteAt < QUOTE_STREAM_FRESHNESS_MS;
      // 파이프 생존은 **본문 프레임을 한 번이라도 받은 뒤**에만 의미가 있다 —
      // 체결 0건 세션(주간거래 BlueOcean 등)은 하트비트만으로 참이 되면 안 된다.
      const quotePipe = freshRef.current.quoteFrameSeen &&
        now - freshRef.current.quotePipeAt < QUOTE_PIPE_FRESHNESS_MS;
      const book = orderbookStreamReady && freshRef.current.bookAt != null &&
        performance.now() - freshRef.current.bookAt < ORDERBOOK_STREAM_FRESHNESS_MS;
      const bookPipe = orderbookStreamReady &&
        now - freshRef.current.bookPipeAt < ORDERBOOK_PIPE_FRESHNESS_MS;
      setStreamAlive((prev) =>
        prev.quote === quote && prev.quotePipe === quotePipe &&
        prev.book === book && prev.bookPipe === bookPipe
          ? prev
          : { quote, quotePipe, book, bookPipe },
      );
    }, STREAM_ALIVE_TICK_MS);
    return () => window.clearInterval(id);
  }, [streamReady, orderbookStreamReady]);

  /**
   * 호가 파이프가 죽어 있는 동안에만 피드 상태를 묻는다.
   *
   * **정상 구간에는 아무 요청도 내지 않는다** — 상시 폴을 얹으면 얻는 것 없이
   * 요청만 는다. 첫 조회를 임계치만큼 미루는 이유는, 마운트 직후 첫 하트비트가
   * 오기 전(최대 5초)에는 파이프가 원래 false 라 데스크를 열 때마다 헛 요청이
   * 한 번씩 나가기 때문이다.
   */
  useEffect(() => {
    if (!orderbookStreamReady) return;
    if (streamAlive.bookPipe) {
      setBookPipeNote(null);
      return;
    }
    let cancelled = false;
    const probe = async () => {
      try {
        const res = await fetchRealtimeFeedStatus();
        if (!cancelled) setBookPipeNote(describeFeedStatus(res));
      } catch {
        if (!cancelled) setBookPipeNote("피드 상태 조회 불가");
      }
    };
    const first = window.setTimeout(() => {
      void probe();
    }, ORDERBOOK_PIPE_FRESHNESS_MS);
    const repeat = window.setInterval(() => {
      void probe();
    }, FEED_STATUS_PROBE_MS);
    return () => {
      cancelled = true;
      window.clearTimeout(first);
      window.clearInterval(repeat);
    };
  }, [orderbookStreamReady, streamAlive.bookPipe]);

  // 어댑터가 구현하지 않은 도메인은 실데이터 부재 사유를 status 에 명시한다
  // (예: 미장 수급/재무). "왜 폴백인지"가 상태 칩 title 에 보여야 한다.
  useEffect(() => {
    if (!ready) return;
    const missing: DeskLiveDomain[] = [];
    if (!adapter.fetchHero) missing.push("hero");
    // 체결 테이프는 전용 스트림(openTapeStream)이든 시세 스트림(openQuoteStream)
    // 파생이든 라이브다 — 둘 다 없을 때만 목업이다.
    if (!adapter.openTapeStream && !adapter.openQuoteStream) missing.push("tape");
    if (!adapter.fetchIntraday) missing.push("intraday");
    if (!adapter.fetchTechnical) missing.push("technical");
    if (!adapter.fetchFlow) missing.push("flow");
    if (!adapter.fetchNews) missing.push("news");
    if (!adapter.fetchCommunity) missing.push("community");
    if (!adapter.fetchStockInfo) missing.push("stockInfo");
    if (!adapter.fetchFinancials) missing.push("financials");
    if (!adapter.fetchAgents) missing.push("agents");
    if (!adapter.fetchAccount) missing.push("account");
    if (!adapter.fetchOrders) missing.push("orders");
    if (missing.length === 0) return;
    setStatus((prev) => {
      const next = { ...prev };
      missing.forEach((domain) => {
        next[domain] = { origin: "sample", error: MISSING_DOMAIN_NOTE };
      });
      return next;
    });
  }, [ready, adapter]);

  // ── 도메인별 독립 effect ──────────────────────────────────────────────
  // 세션 민감 도메인(quote/hero/candles/orderbook/intraday/technical)은 세션이
  // deps 에 있어
  // 탭 전환 즉시 재조회한다. 나머지는 ref 로 최신 세션을 읽기만 한다.

  useEffect(() => {
    if (!quoteReady) return;
    // 조회 전용 상품 코드는 시세 요청에서 제외하고 워치리스트 시세만 유지한다.
    const fetcher = readOnlyProduct
      ? adapter.fetchWatchlist ?? adapter.fetchQuote
      : code ? adapter.fetchQuote : adapter.fetchWatchlist ?? adapter.fetchQuote;
    return runDomain("quote", fetcher, () => {
      const now = Date.now();
      // 스트림이 신선하고, 마지막 폴이 바닥 주기 안이면 이번 회차는 쉰다.
      return (
        now - freshRef.current.quoteAt < QUOTE_STREAM_FRESHNESS_MS &&
        now - freshRef.current.quotePollAt < QUOTE_POLL_FLOOR_MS
      );
    });
  }, [quoteReady, code, session, adapter, runDomain, readOnlyProduct]);

  // hero 도 세션 민감 도메인이 됐다 — fetchHero 가 활성 세션을 `market=` 으로
  // 넘겨 조회하므로(예전엔 J 고정) 탭 전환에 재조회가 걸려야 한다.
  useEffect(() => {
    if (!equityReady) return;
    return runDomain("hero", adapter.fetchHero);
  }, [equityReady, session, adapter, runDomain]);

  useEffect(() => {
    if (!equityReady) return;
    return runDomain("candles", adapter.fetchCandles);
  }, [equityReady, candleSession, timeframe, adapter, runDomain, candleRefreshTick, usAuthority?.authority_generation]);

  // N15-R3-2: consume the server-issued F lifetime (local-clock relative, so a
  // skewed browser clock cannot stretch it). At expiry the value is withdrawn
  // and one fresh D snapshot is requested; a floor prevents a refresh loop
  // when the server answers with an already-expired or failing block.
  const sessionFormingBar = overlay.sessionFormingBar;
  useEffect(() => {
    const delay = sessionFormingExpiryDelay(sessionFormingBar);
    if (delay == null || !sessionFormingBar) return;
    const target = sessionFormingBar;
    const timer = window.setTimeout(() => {
      setOverlay((prev) =>
        prev.sessionFormingBar === target
          ? { ...prev, sessionFormingBar: expireSessionForming(target) }
          : prev,
      );

    }, delay);
    return () => window.clearTimeout(timer);
  }, [sessionFormingBar]);

  useEffect(() => {
    if (!equityReady) return;
    return runDomain("orderbook", adapter.fetchOrderbook, () => {
      // LS 스트림이 사다리·강도를 모두 싣는 동안 REST 스냅샷은 완전히 쉰다.
      // 종전 10초 바닥 폴은 LS REST 응답을 먼저 반환해, 주석에 적었던 KIS 전용
      // 예상체결가/량도 실제로는 채우지 못하면서 `/orderbook`과 보조 `/prices`만
      // 늘렸다. 호가 프레임이 2초 멎으면 보조 조회를 재개한다.
      // 하트비트는 연결 생존만 증명하며 데이터 신선도를 연장하지 않는다.
      return freshRef.current.bookAt != null &&
        performance.now() - freshRef.current.bookAt < ORDERBOOK_STREAM_FRESHNESS_MS;
    });
  }, [equityReady, session, adapter, runDomain]);

  // ── 시세 스트림(SSE) ──────────────────────────────────────────────────
  // 연결은 **구독 전 종목 1개**. 선택 종목이 구독 목록 안에 있으면 종목을 바꿔도
  // codes 집합이 그대로라 재연결이 없다.
  //
  // codes 는 라이브 워치리스트와 계좌 보유종목에서 뽑는다(목업 목록은 실 시세가
  // 없으므로 제외). 보유 수량은 계좌 폴이 계속 소유하고 이 구독은 평가 가격만 준다.
  // overlay 는 폴마다 새 배열을 만들지만 정렬된 **문자열 키**가 같으면 effect 가
  // 다시 돌지 않는다 — 기존 데스크 liveStreamCodesKey 와 같은 선례.
  const selectedCode = useMemo(
    () => (readOnlyProduct ? "" : adapter.normalizeCode ? adapter.normalizeCode(code) : code),
    [adapter, code, readOnlyProduct],
  );
  const streamCodesKey = useMemo(() => {
    const rows = watchlist ?? [];
    return deskPortfolioQuoteCodes(
      rows.filter(item => !item.symbolUnconfirmed),
      overlay.holdings ?? [],
      rows.some(item => item.code === selectedCode && item.symbolUnconfirmed) ? "" : selectedCode,
    ).join(",");
  }, [watchlist, overlay.holdings, selectedCode]);
  const sidebarCodesKey = Array.from(new Set((watchlist ?? []).filter(row => !row.symbolUnconfirmed).map(row => row.code))).sort().join(",");
  const [tabId] = useState(() => typeof window === "undefined" ? "" : Array.from(crypto.getRandomValues(new Uint32Array(4)), value => value.toString(16).padStart(8, "0")).join(""));
  // Each stream owns one lease. Sharing a key would let the later connection
  // replace the other stream's lease and its channel-specific demand.
  const quoteDemand = useMemo<DeskStreamDemand>(() => ({
    tabId: `${tabId}-trade`, selectedCode, sidebarCodes: sidebarCodesKey.split(",").filter(Boolean),
  }), [tabId, selectedCode, sidebarCodesKey]);
  const bookDemand = useMemo(() => ({ ...quoteDemand, tabId: `${tabId}-book` }), [quoteDemand, tabId]);

  // 선택 종목·축은 연결의 리스 문맥이다. 배치 콜백은 최신 선택을 ref로 읽는다.
  const streamContextKey = `${exchange ?? ""}:${selectedCode}:${session}`;
  const selectedCodeRef = useRef(selectedCode);
  const streamContextRef = useRef(streamContextKey);
  useLayoutEffect(() => {
    selectedCodeRef.current = selectedCode;
    streamContextRef.current = streamContextKey;
  }, [selectedCode, streamContextKey]);

  // 테이프 리듀서는 문맥(종목·세션)에 묶인 누적 상태다 — 문맥이 바뀌면 통째로
  // 새로 만든다. 안 그러면 업틱/다운틱 방향이 이전 종목 가격 기준으로 남고,
  // 이전 세션 체결 행이 새 탭에 섞인다(규칙 12).
  const [tapeStore] = useState(() => ({ key: "", seededKey: "", reducer: createTapeReducer() }));


  const applyQuoteFrames = useCallback(
    (frames: DeskLiveQuoteFrame[]) => {
      if (frames.length === 0) return;
      const now = Date.now();
      freshRef.current.quoteAt = now;
      freshRef.current.quotePipeAt = now;
      freshRef.current.quoteFrameSeen = true;

      const contextKey = streamContextRef.current;
      const selected = selectedCodeRef.current;
      enterTapeContext(tapeStore, contextKey, createTapeReducer);
      const tape = tapeStore.reducer;

      // 테이프는 배치 안 **전 프레임을 순서대로** 소비한다(체결 순서가 의미다).
      let tapeChanged = false;
      const mine: DeskLiveQuoteFrame[] = [];
      for (const frame of frames) {
        if (frame.code !== selected) continue;
        mine.push(frame);
        if (frame.tradeVolume > 0) {
          tape.push({
            price: frame.price,
            qty: frame.tradeVolume,
            tradeTime: frame.tradeTime,
            tradingDate: frame.tradingDate,
          });
          tapeChanged = true;
        }
      }
      const tapeRows = tapeChanged ? tape.rows() : null;

      // **스파크라인은 여기서 건드리지 않는다.** 세션이 스트림 effect deps 에
      // 들어가 탭 전환 시 재연결되지만, 라이브 틱을 시드 꼬리에 붙이면 x축이
      // 왜곡된다 — 30초 격자 하루치 뒤에 수십 초를 붙이는 꼴이다. 근거 전문은
      // live/spark.ts 상단 "라이브 틱을 꼬리에 붙이지 않는 이유".
      setLiveState((prev) => ({
        ...prev,
        // sparkByCode 는 시드 폴에서만 바뀐다 — 여기서 매 배치 새 배열을 만들면
        // 프레임이 오지도 않은 종목까지 참조가 바뀌어 사이드바 전체가 다시 그려진다.
        tape: tapeRows ?? prev.tape,
        quoteFrameAt: now,
      }));

      // 화면 값(가격·사이드바·테이프)은 위 `setLiveState` 하나로 끝났다.
      // 여기서 하는 일은 **status 칩 갱신뿐**이고, 그것만 1Hz 로 스로틀한다 —
      // `overlay` 를 건드리면 overlay 를 읽는 모든 병합 useMemo 가 함께 무효화된다.
      if (now - statusThrottleRef.current.quoteAt >= STATUS_THROTTLE_MS) {
        statusThrottleRef.current.quoteAt = now;
        const syncedAt = nowTimeLabel();
        setStatus((prev) => ({
          ...prev,
          quote: { origin: "live", syncedAt, error: prev.quote.error },
        }));
      }
      if (tapeChanged && now - statusThrottleRef.current.tapeAt >= STATUS_THROTTLE_MS) {
        statusThrottleRef.current.tapeAt = now;
        setStatus((prev) => ({ ...prev, tape: { origin: "live", syncedAt: nowTimeLabel() } }));
      }
    },
    [tapeStore],
  );

  // Chart input branches before the current-session quote filter. Minute
  // batches retain received OHLCV; the renderer applies each chart's policy.
  const applyRawQuoteFrames = useCallback((frames: DeskLiveQuoteFrame[]) => {
    if (quoteDisconnectedRef.current && frames.length) {
      quoteDisconnectedRef.current = false;
      if (!pendingChartValidation.current) pendingChartValidation.current = "reconnect";
      setCandleRefreshTick(tick => tick + 1);
    }
    const selected = selectedCodeRef.current;
    const mine = frames.filter(frame => frame.code === selected);
    for (const tick of chartTicksForBatch(
      mine,
      timeframeRef.current,
      rules.tickGenerationSource === "deskChart" ? deskRequestGenerationRef.current : null,
      rules.tickGenerationSource === "deskChart",
    )) ticks.publish(tick);
  }, [rules, ticks]);

  const handleQuoteDown = useCallback((error: string) => {
    // A disconnection is not a reconnection. Keep periodic API checks running
    // until a real quote frame proves that the stream has returned.
    quoteDisconnectedRef.current = true;
    // 파이프 생존과 데이터 신선도를 즉시 해제한다 — 12초 타임아웃을 기다리지
    // 않고 연결 끊김을 화면에 바로 반영한다(끊김 숨기기 금지).
    freshRef.current.quoteAt = 0;
    freshRef.current.quotePipeAt = 0;
    freshRef.current.quoteFrameSeen = false;
    setStreamAlive(prev => prev.quote || prev.quotePipe ? { ...prev, quote: false, quotePipe: false } : prev);
    setStatus((prev) => ({
      ...prev,
      quote: { ...prev.quote, error },
      tape:
        prev.tape.origin === "live"
          ? { ...prev.tape, error }
          : { origin: "sample", error },
    }));
  }, []);

  // 파이프 생존 신호(하트비트/본문 프레임) — `quoteAt`(3초 데이터 신선도)과
  // `quoteFrameSeen` 은 건드리지 않는다. 따라서 체결 0건 세션은 하트비트만으로
  // `실시간 연결됨` 이 되지 않고, 주문/폴 보호 임계도 연장되지 않는다.
  const handleQuoteHeartbeat = useCallback(() => {
    freshRef.current.quotePipeAt = Date.now();
  }, []);
  // SSE 첫 onerror — 즉시 파이프 생존 해제. 재연결 프레임이 다시 살린다.
  const handleQuoteDisconnect = useCallback(() => {
    freshRef.current.quoteAt = 0;
    freshRef.current.quotePipeAt = 0;
    freshRef.current.quoteFrameSeen = false;
    setStreamAlive(prev => prev.quote || prev.quotePipe ? { ...prev, quote: false, quotePipe: false } : prev);
  }, []);

  // 데스크와 포트폴리오가 같은 quote-only owner를 쓴다. 데스크는 선택/축과
  // 사이드바 수요가 바뀔 때 리스 연결을 갱신한다.
  // 프레임 자기서술 축 검사는 공용 store에서 먼저 끝나며, 이 콜백은 같은 축의
  // 프레임만 받아 테이프/차트 틱/status를 갱신한다.
  const quoteStream = useQuoteOnlyStream({
    market,
    session,
    codes: streamCodesKey.split(",").filter(Boolean),
    selectedCode,
    deskDemand: quoteDemand,
    timeframe,
    usAuthority: rules.requiresSessionAuthority ? usAuthority : undefined,
    enabled: streamReady,
    openStream: adapter.openQuoteStream,
    pollIntervalMs: adapter.intervals.candles,
    onFrames: applyQuoteFrames,
    onRawFrames: applyRawQuoteFrames,
    onDown: handleQuoteDown,
    onHeartbeat: handleQuoteHeartbeat,
    onDisconnect: handleQuoteDisconnect,
  });

  // ── 스파크라인 백필 ───────────────────────────────────────────────────
  // 새 훅으로 쪼개지 않는다(규칙 14) — 구독 목록(streamCodesKey)·세션·시장을
  // 이미 여기서 알고 있고, 결과가 들어가는 `sparkStore` 도 이 훅의 것이다.
  //
  // 폴 상태는 effect 밖 ref 에 둔다. 구독 목록이 바뀌면(종목을 목록 밖에서 고를
  // 때 등) effect 가 재시작하는데, 그때마다 즉시 재조회하면 세션당 수 MB 를
  // 반복해 끌어온다. 마지막 조회 시각을 기억해 **남은 시간만큼만 기다렸다가**
  // 이어서 돈다. 세션/시장이 바뀌면 키가 달라져 즉시 1회 돈다.
  const seedPollRef = useRef({
    key: "",
    codesKey: "",
    at: 0,
    delayMs: SPARK_SEED_POLL_MS,
    signature: NO_SEED_SIGNATURE,
    sessionOpen: undefined as boolean | undefined,
  });

  useEffect(() => {
    const fetchSparkSeed = adapter.fetchSparkSeed;
    if (!equityReady || !fetchSparkSeed) return;
    const codes = streamCodesKey.split(",").filter(Boolean);
    if (codes.length === 0) return;

    const poll = seedPollRef.current;
    // 세션 축이 없는 시장은 키에 세션을 넣지 않는다 — 넣으면 탭을 누를 때마다
    // 같은 응답을 즉시 다시 받는다(위 세션 리셋 주석과 같은 이유).
    const pollKey = adapter.sparkSeedSessionScoped
      ? `${adapter.market}:${session}`
      : adapter.market;
    if (poll.key !== pollKey) {
      poll.key = pollKey;
      poll.codesKey = "";
      poll.at = 0;
      poll.delayMs = SPARK_SEED_POLL_MS;
      poll.signature = NO_SEED_SIGNATURE;
      poll.sessionOpen = undefined;
    }

    let cancelled = false;
    let timer: number | null = null;
    let skippedHidden = false;

    const run = async () => {
      if (cancelled) return;
      if (document.visibilityState === HIDDEN_VISIBILITY_STATE) {
        skippedHidden = true;
        return;
      }
      skippedHidden = false;
      poll.at = Date.now();
      try {
        const result = await fetchSparkSeed({
          code: selectedCodeRef.current,
          session: sessionRef.current,
          timeframe: timeframeRef.current,
          codes,
          ...(usAuthorityRef.current ? { usAuthority: usAuthorityRef.current } : {}),
        });
        if (cancelled) return;
        let changed = false;
        for (const [code, seed] of Object.entries(result.seeds)) {
          const entry = sparkStore.get(code) ?? emptySparkEntry();
          const next = applySparkSeed(entry, seed);
          // applySparkSeed 는 값이 그대로면 같은 객체를 돌려준다 — 레코더가 아직
          // 쓰지 않은 회차에 리렌더를 만들지 않기 위한 계약이다.
          if (next === entry && sparkStore.has(code)) continue;
          sparkStore.set(code, next);
          changed = true;
        }
        const signature = sparkSeedSignature(result.seeds);
        // 백오프는 "레코더가 더 쓰지 않는다"(마감·주말)를 위한 것이지
        // **"아직 시작 안 했다"(개장 전)를 위한 게 아니다.** 시드가 하나도 없는
        // 회차에 물러서면, 개장 전부터 켜 둔 화면이 09:00 이후 최대 5분간 빈 칸으로
        // 남는다 — J/NX 탭은 축 게이트 때문에 라이브 틱이 0건이라 이 폴이 유일한
        // 동기화 경로다. 그래서 seeds 가 비면 기본 주기를 유지한다.
        const hasSeeds = Object.keys(result.seeds).length > 0;
        // 서버가 "열린 축"이라 한 구간에서는 늘리지 않는다 — 같은 값이 와도 장중 수신
        // 장애를 5분 뒤에야 알게 되는 것이 갱신 지연이다. 닫힌 축(서버 확인)만 물러선다.
        poll.sessionOpen = result.sessionOpen;
        poll.delayMs =
          result.sessionOpen === false && hasSeeds && signature === poll.signature
            ? Math.min(poll.delayMs * 2, SPARK_SEED_POLL_MAX_MS)
            : SPARK_SEED_POLL_MS;
        poll.signature = signature;
        // 백필은 프레임 없이도 화면에 닿아야 한다(백필의 존재 이유) — 시드가
        // 실제로 앞으로 갔을 때만 스냅샷을 갱신한다.
        if (changed) {
          const snap = snapshotSparkSeries(sparkStore);
          setLiveState((prev) => ({
            ...prev,
            sparkByCode: snap.values,
            sparkTimesByCode: snap.times,
            sparkBasisByCode: snap.basis,
          }));
        }
        const hasCurve = codes.some(code => (sparkStore.get(code)?.seed.length ?? 0) >= 2);
        const note = sparkNoteFor({
          codes, hasCurve, timeZone: rules.timeZone, sessionOpen: result.sessionOpen,
          lastEndTs: code => sparkStore.get(code)?.seedEndTs ?? 0,
          skipped: result.skipped, resultNote: result.note,
        });
        setSparkNote((prev) => (prev === note ? prev : note));
      } catch (error) {
        if (cancelled) return;
        // 백필 실패는 곡선만 짧아질 뿐이라 quote 도메인 status 를 실패로 내리지
        // 않는다(가격/등락은 폴·스트림이 따로 채운다). 사유만 남기고 물러선다.
        if (poll.sessionOpen === false) poll.delayMs = Math.min(poll.delayMs * 2, SPARK_SEED_POLL_MAX_MS);
        const message = sparkNoteFor({
          codes, hasCurve: codes.some(code => (sparkStore.get(code)?.seed.length ?? 0) >= 2), timeZone: rules.timeZone, sessionOpen: poll.sessionOpen,
          lastEndTs: code => sparkStore.get(code)?.seedEndTs ?? 0,
          error: errorMessage(error, "추세선 조회 실패"),
        });
        setSparkNote((prev) => (prev === message ? prev : message));
      } finally {
        poll.at = Date.now();
        if (!cancelled) {
          timer = window.setTimeout(() => void run(), poll.delayMs);
        }
      }
    };

    // 목록이 **늘어난** 회차는 기다리지 않는다. 시장 전환 직후에는 codes 가
    // 선택 종목 1개뿐이고 워치리스트 폴이 ~300ms 뒤에 나머지를 채우는데, 그때
    // 다음 주기까지 기다리면 사이드바가 최대 30초간 곡선 하나만 그린다.
    // 같은 목록으로 다시 돌아온 회차(같은 codesKey)는 남은 시간을 지킨다 —
    // 목록 밖 종목을 연타할 때 같은 응답을 반복해 끌어오지 않기 위해서다.
    const missingSeed = codes.some((code) => (sparkStore.get(code)?.seed.length ?? 0) === 0);
    const grew = missingSeed && poll.codesKey !== streamCodesKey;
    poll.codesKey = streamCodesKey;
    const wait =
      poll.at === 0 || grew ? 0 : Math.max(0, poll.at + poll.delayMs - Date.now());
    timer = window.setTimeout(() => void run(), wait);
    const onVisibility = () => {
      if (
        document.visibilityState !== HIDDEN_VISIBILITY_STATE &&
        skippedHidden
      ) {
        skippedHidden = false;
        if (timer != null) window.clearTimeout(timer);
        timer = null;
        void run();
      }
    };
    document.addEventListener("visibilitychange", onVisibility);
    return () => {
      cancelled = true;
      if (timer != null) window.clearTimeout(timer);
      document.removeEventListener("visibilitychange", onVisibility);
    };
  }, [equityReady, session, adapter, streamCodesKey, sparkStore]);

  // ── 호가 스트림(SSE) ──────────────────────────────────────────────────
  // 연결은 **선택 종목 1개**. 이 연결의 체결(tick) 이벤트에서는 체결강도만
  // 취한다 — 가격 권위는 위 시세 스트림 하나로 고정한다(kr.ts 주석 참고).
  useLayoutEffect(() => {
    receivedBookRef.current = null;
    setLiveState(prev => !prev.bookReceivedOnConnection ? prev : { ...prev, bookFrameAt: 0, bookReceivedOnConnection: false });
    if (!orderbookStreamReady || orderbookStreamSession == null || !adapter.openOrderbookStream) {
      freshRef.current.bookAt = null;
      freshRef.current.bookPipeAt = 0;
      setStreamAlive(prev => prev.book || prev.bookPipe ? { ...prev, book: false, bookPipe: false } : prev);
      setBookPipeNote(null);
      return;
    }
    let gapTimer: number | null = null;
    const snapshot = (book: DeskLiveBookFrame, tradeStrength: number | null, syncedAt = book.quotedLabel ?? "호가 시각 없음"): DeskLiveBookSnapshot => ({
      ...book, tradeStrength, syncedAt, orderbookStrength: deriveOrderbookStrength(book.totalBid,book.totalAsk), spread: ladderSpread(book.asks,book.bids),
    });
    const touch = (book: DeskLiveBookFrame) => {
      freshRef.current.bookAt = book.receivedAt;
      freshRef.current.bookPipeAt = Date.now();
      if (gapTimer != null) window.clearTimeout(gapTimer);
      gapTimer = window.setTimeout(() => { gapTimer = null; orderbookPollRef.current?.(); }, Math.max(0,book.receivedAt+ORDERBOOK_STREAM_FRESHNESS_MS-performance.now()));
    };
    const close = adapter.openOrderbookStream(
      { ...makeCtx(), session: orderbookStreamSession, deskDemand: bookDemand },
      (book, tradeStrength, syncedAt) => {
        const now = Date.now();
        touch(book);
        const native = snapshot(book,tradeStrength,syncedAt);
        if (!receivedBookRef.current || receivedBookRef.current.receivedAt <= native.receivedAt) receivedBookRef.current = native;
        setLiveState(prev => prev.bookReceivedOnConnection && sameBook(prev.book, native) &&
          prev.book?.tradeStrength === native.tradeStrength ? prev
          : { ...prev, book: native, bookFrameAt: now, bookReceivedOnConnection: true });
        // 사다리·강도는 위 `live.book` 하나로 끝났다(소비자가 5Hz 로 읽는다).
        // 여기서는 status 칩만 1Hz 로 갱신한다 — overlay 미러는 두지 않는다.
        // 예상체결은 별도 auction 이벤트/상태가 소유한다.
        if (now - statusThrottleRef.current.bookAt >= STATUS_THROTTLE_MS) {
          statusThrottleRef.current.bookAt = now;
          setStatus((prev) => prev.orderbook.origin === "live" && prev.orderbook.syncedAt === syncedAt &&
            prev.orderbook.error === undefined ? prev : {
              ...prev, orderbook: { origin: "live", syncedAt },
            });
        }
      },
      (error) => {
        if (gapTimer != null) { window.clearTimeout(gapTimer); gapTimer = null; }
        freshRef.current.bookPipeAt = 0;
        freshRef.current.bookAt = null;
        receivedBookRef.current = null;
        setLiveState(prev => ({ ...prev, bookFrameAt: 0, bookReceivedOnConnection: false }));
        setStreamAlive((prev) => ({ ...prev, bookPipe: false, book: false }));
        orderbookPollRef.current?.();
        setStatus((prev) => ({ ...prev, orderbook: { ...prev.orderbook, error } }));
      },
      // 하트비트/축 프레임 — 데이터는 없지만 파이프가 살아 있다는 신호다.
      // 리렌더를 유발하지 않는다(ref 스탬프만 찍고, 판정은 1초 인터벌이 한다).
      () => {
        freshRef.current.bookPipeAt = Date.now();
      },
      (auction) => { auctionRevision.current += 1; setOverlay((prev) => ({ ...prev, auction })); },
      (book, strength) => {
        const first = receivedBookRef.current == null;
        const native = snapshot(book,strength);
        receivedBookRef.current = native; touch(book);
        if (first) setLiveState(prev => ({ ...prev, book: native, bookFrameAt: Date.now(), bookReceivedOnConnection: true }));
      },
      (bookState) => setLiveState(prev => sameRealtimeState(prev.bookState, bookState) ? prev : { ...prev, bookState }),
      (bookSnapshot) => setLiveState(prev => sameBook(prev.bookSnapshot, bookSnapshot) ? prev : { ...prev, bookSnapshot }),
    );
    return () => {
      close();
      if (gapTimer != null) window.clearTimeout(gapTimer);
    };
  }, [orderbookStreamReady, orderbookStreamSession, adapter, makeCtx, bookDemand]);

  // 체결 목록 초기값 — 종목·세션 문맥에 들어올 때 **한 번만** 증권사의 최근 체결을 읽어
  // 테이프 리듀서에 seed 한다(주기 조회 아님, 탭 가시성 복귀로 다시 읽지 않는다).
  // 늦게 도착해도 리듀서가 시각으로 잘라 합치므로 그 사이 받은 실시간 체결을 덮지 않는다.
  // 실패·미제공·기록 없음은 빈 목록을 정상처럼 두지 않고 고정 문구(tapeNote)로 밝힌다.
  useEffect(() => {
    if (!equityReady || !adapter.fetchRecentTrades) return;
    const key = streamContextKey;
    const entered = enterTapeContext(tapeStore, key, createTapeReducer);
    if (entered === "skip") return;
    // 문맥이 바뀌면 목록은 새로 채운다(B1). 안내는 문맥 키별로 남아 있어 같은 종목·축 재진입의 첫 렌더부터
    // 그 키의 마지막 안내가 보이고(효과 뒤 채움이 아님), 새 결과가 오면 그 키의 안내만 바뀐다.
    if (entered === "reset-and-fetch") setLiveState((prev) => ({ ...prev, tape: null }));
    let cancelled = false;
    const controller = new AbortController();
    const withNote = (prev: LiveState, tapeNote: TapeNote | null): LiveState => ({ ...prev, tapeNotes: withTapeNote(prev.tapeNotes, key, tapeNote) });
    const note = (tapeNote: TapeNote | null) => setLiveState((prev) => withNote(prev, tapeNote));
    adapter
      .fetchRecentTrades({ code, exchange, session: sessionRef.current, timeframe: timeframeRef.current, signal: controller.signal })
      .then((result) => {
        if (cancelled || tapeStore.key !== key) return;
        tapeStore.seededKey = key;
        const tapeNote = tapeSeedNote(result);
        if (result.status === "unsupported") return note(tapeNote);
        if (result.status === "empty") {
          // 완전한 응답에 체결이 없다 — 빈 목록이되 사유를 밝힌다(이미 받은 실시간 체결은 그대로).
          setLiveState((prev) => ({ ...withNote(prev, tapeNote), tape: tapeStore.reducer.rows() }));
          return;
        }
        // 불완전(더 있음·연속 여부 불명)은 「체결 없음」으로 두지 않는다 — 얻은 행이 없으면 안내만 하고 목록을 비우지 않는다.
        if (result.rows.length === 0) return note(tapeNote);
        tapeStore.reducer.seed(result.rows);
        const rows = tapeStore.reducer.rows();
        setLiveState((prev) => ({ ...withNote(prev, tapeNote), tape: rows }));
        setStatus((prev) => ({ ...prev, tape: { origin: "live", syncedAt: nowTimeLabel() } }));
      })
      .catch(() => {
        if (cancelled || tapeStore.key !== key) return;
        tapeStore.seededKey = key;
        note(TAPE_SEED_FAILED);
      });
    return () => {
      cancelled = true;
      controller.abort();
    };
  }, [equityReady, adapter, streamContextKey, code, exchange, tapeStore]);

  // 체결 테이프 전용 스트림 — `openQuoteStream` 이 없는 시장(us)만 사용한다.
  // 둘 다 열면 같은 md:tick 채널을 두 연결로 받게 되므로 배타적이다.
  useEffect(() => {
    if (!equityReady || adapter.openQuoteStream || !adapter.openTapeStream) return;
    return adapter.openTapeStream(
      makeCtx(),
      (trades, syncedAt) => {
        setLiveState((prev) => ({ ...prev, tape: trades }));
        // 이 경로는 배치가 없어 프레임당 1회다. 미장 체결 빈도에서는 원래부터
        // 그렇게 돌던 코드라 동작을 바꾸지 않고 overlay 도 그대로 채운다.
        setOverlay((prev) => ({ ...prev, tape: trades }));
        setStatus((prev) => ({ ...prev, tape: { origin: "live", syncedAt } }));
      },
      (error) => {
        setStatus((prev) =>
          prev.tape.origin === "live"
            ? { ...prev, tape: { ...prev.tape, error } }
            : { ...prev, tape: { origin: "sample", error } },
        );
      },
    );
  }, [equityReady, adapter, makeCtx]);

  useEffect(() => {
    if (!intradayReady) return;
    return runDomain("intraday", adapter.fetchIntraday);
  }, [intradayReady, historySession, adapter, runDomain, entry.key]);

  // ── 저장 기록 lazy 조회 ──────────────────────────────────────────────
  // 최초에는 date 없이 1콜해 날짜 목록+최신 계열을 함께 받고, 이후 날짜는 사용자가
  // 칩을 눌렀을 때만 조회한다. 새 훅으로 쪼개지 않고 데스크 controller 안에서
  // 종목·세션 문맥과 요청 수명·캐시를 함께 관리한다(규칙 14).
  const intradayHistoryContext = `${market}:${exchange ?? ""}:${
    adapter.normalizeCode ? adapter.normalizeCode(code) : code
  }:${session}`;

  const applyIntradayHistory = useCallback((result: DeskIntradayHistoryResult) => {
    setOverlay((prev) => {
      const recorded = { ...(prev.intraday?.recorded ?? {}) };
      if (result.selectedDate) {
        // series=null도 "조회 완료·0점"이다. undefined로 두면 화면이 pending으로
        // 오해하므로 빈 배열로 확정한다.
        recorded[result.selectedDate] = result.points ?? [];
      }
      return {
        ...prev,
        intraday: {
          ...(prev.intraday ?? {}),
          recordedDates: result.dates,
          recorded,
        },
        intradayHistory: { phase: "live" },
      };
    });
  }, []);

  const loadIntradayHistory = useCallback(
    async (date?: string) => {
      const fetcher = adapter.fetchIntradayHistory;
      if (!equityReady || !fetcher) return;
      const contextKey = intradayHistoryContext;
      const cacheKey = `${contextKey}:${date ?? "__latest__"}`;
      const cached = intradayHistoryCache.get(cacheKey);
      if (cached) {
        intradayHistoryRequestRef.current += 1;
        if (intradayHistoryContextRef.current === contextKey) {
          applyIntradayHistory(cached);
        }
        return;
      }

      const requestId = intradayHistoryRequestRef.current + 1;
      intradayHistoryRequestRef.current = requestId;
      setOverlay((prev) => ({
        ...prev,
        intradayHistory: { phase: "pending", reason: "저장 기록 동기화 중" },
      }));
      try {
        const result = await fetcher(makeCtx(), date);
        if (
          requestId !== intradayHistoryRequestRef.current ||
          intradayHistoryContextRef.current !== contextKey
        ) {
          return;
        }
        intradayHistoryCache.set(cacheKey, result);
        if (result.selectedDate) {
          intradayHistoryCache.set(`${contextKey}:${result.selectedDate}`, result);
        }
        applyIntradayHistory(result);
      } catch (error) {
        if (
          requestId !== intradayHistoryRequestRef.current ||
          intradayHistoryContextRef.current !== contextKey
        ) {
          return;
        }
        setOverlay((prev) => ({
          ...prev,
          intradayHistory: {
            phase: "failed",
            reason: errorMessage(error, "저장 기록 조회 실패"),
          },
        }));
      }
    },
    [
      adapter,
      applyIntradayHistory,
      intradayHistoryCache,
      intradayHistoryContext,
      makeCtx,
      equityReady,
    ],
  );

  useEffect(() => {
    intradayHistoryContextRef.current = intradayHistoryContext;
    intradayHistoryRequestRef.current += 1;
    if (!equityReady) return;
    if (!adapter.fetchIntradayHistory) {
      setOverlay((prev) => ({
        ...prev,
        intradayHistory: {
          phase: "unsupported",
          reason: "이 시장은 저장 기록 조회를 지원하지 않습니다",
        },
      }));
      return;
    }
    void loadIntradayHistory();
  }, [equityReady, adapter, intradayHistoryContext, loadIntradayHistory]);

  const selectIntradayHistoryDate = useCallback(
    (date: string) => {
      if (date) void loadIntradayHistory(date);
    },
    [loadIntradayHistory],
  );

  // 지표도 세션 민감 도메인이다 — kr.ts 의 fetchTechnical 이 `market=` 로 축을
  // 넘겨 계산한다. deps 에 session 이 빠져 있어서 탭을 바꿔도 재조회가 안 걸렸고,
  // 폴 주기(5분) 내내 **직전 축 지표**가 새 탭에 그대로 남아 있었다(규칙 12).
  useEffect(() => {
    if (!equityReady) return;
    return runDomain("technical", adapter.fetchTechnical);
  }, [equityReady, historySession, adapter, runDomain]);

  // 수급도 세션 민감 도메인이다 — 시간대별 투자자 추이의 거래소 축(K/N/U)이
  // 세션 탭에서 나오므로, 탭 전환 즉시 기준선을 새 문맥으로 다시 채워야
  // 직전 세션 곡선이 남지 않는다(규칙 12).
  //
  // 호출량(규칙 7): 이 effect 는 탭 클릭마다 fetchFlow 를 즉시 1회 돌린다. 그
  // 안에서 **세션과 무관한** 종목 수급은 kr.ts의 flowBaseCache가 55초간
  // 재사용하므로 탭 연타가 원호출로 번지지 않는다. 시장 전체 summary/곡선은
  // 정규장 탭에서만 다시 나가고 게이트웨이 캐시(60초)가 받는다.
  useEffect(() => {
    if (!flowReady) return;
    if (market === "kr") setStatus(prev => ({ ...prev, flow: { origin: "sample", loading: true } }));
    return runDomain("flow", adapter.fetchFlow);
  }, [flowReady, session, adapter, runDomain, market]);

  // Same gate and lifetime for REST, polling, visibility and the flow stream.
  useEffect(() => {
    if (!streamReady || !flowReady || !adapter.openFlowStream) return;
    let cancelled = false;
    const scope = requestScope.current;
    const current = () => !cancelled && scope.identity === requestScope.current.identity &&
      scope.session === requestScope.current.session && requestScope.current.flowActive;
    const close = adapter.openFlowStream(
      makeCtx(),
      (patch, syncedAt) => {
        if (!current()) return;
        setOverlay((prev) => ({ ...prev, flow: { ...(prev.flow ?? {}), ...patch } }));
        setStatus((prev) => ({ ...prev, flow: { origin: "live", syncedAt } }));
      },
      (error) => {
        if (!current()) return;
        setStatus((prev) => ({ ...prev, flow: { ...prev.flow, error, loading: false } }));
      },
    );
    return () => { cancelled = true; close(); };
  }, [streamReady, flowReady, session, adapter, makeCtx]);

  useEffect(() => {
    if (!equityReady) return;
    return runDomain("news", adapter.fetchNews);
  }, [equityReady, adapter, runDomain]);

  useEffect(() => {
    if (!equityReady) return;
    return runDomain("community", adapter.fetchCommunity);
  }, [equityReady, adapter, runDomain]);

  // 기업정보(개요·공시·리포트·재무 요약)는 **재무와 별도 도메인**이다. 패널
  // 콜드 빌드가 6~17초라 같은 effect 에 묶으면 재무 카드까지 그만큼 늦고, 실패도
  // 같이 번진다. 도메인이 갈려 있으니 폴 주기(15분)도 따로 잡힌다.
  const [stockInfoRetry, setStockInfoRetry] = useState(0);
  // 상품 판정 프로브 실패는 잠금을 풀지 않고(fail-closed) 실패 문구와 재시도 경로만 노출한다.
  // 종목 키를 함께 저장해 종목 전환 첫 프레임에 이전 종목의 확인 실패가 깜빡이지 않게 한다.
  const productProbeKey = `${market}:${code}`;
  const [productProbeErrorState, setProductProbeErrorState] = useState<{ key: string; message: string } | null>(null);
  const productProbeError = productProbeErrorState?.key === productProbeKey ? productProbeErrorState.message : null;
  const setProductProbeError = (message: string | null) => {
    setProductProbeErrorState(message ? { key: productProbeKey, message } : null);
  };
  const [productProbeRetry, setProductProbeRetry] = useState(0);
  const retryProductInfo = useCallback(() => {
    setProductProbeErrorState(null);
    setProductProbeRetry(n => n + 1);
  }, []);
  const retryStockInfo = useCallback(() => {
    setStatus(prev => ({ ...prev, stockInfo: { origin: "sample", loading: true } }));
    setStockInfoRetry(n => n + 1);
    setProductProbeErrorState(null);
    setProductProbeRetry(n => n + 1);
  }, []);
  useEffect(() => {
    if (!ready) return;
    if (!readOnlyProduct) return runDomain("stockInfo", adapter.fetchStockInfo);
    // 조회 전용 상품은 context-service 4패널 대신 상품 정보 단독 1건만 조회한다.
    const controller = new AbortController();
    setStatus(prev => ({ ...prev, stockInfo: { origin: "sample", loading: true } }));
    getDeskProductInfo(market, code, {
      ...(productType ? { productType } : {}),
      signal: controller.signal,
    })
      .then(productInfo => {
        if (controller.signal.aborted) return;
        setOverlay(prev => ({
          ...prev,
          stockInfo: { facts: [], financials: [], filings: [], reports: [], productInfo },
        }));
        setStatus(prev => ({ ...prev, stockInfo: { origin: "live", syncedAt: nowTimeLabel() } }));
      })
      .catch(error => {
        if (controller.signal.aborted) return;
        setStatus(prev => ({ ...prev, stockInfo: { origin: "sample", error: errorMessage(error, "상품 정보 조회 실패") } }));
      });
    return () => controller.abort();
    // stockInfoRetry: 「다시 시도」 버튼이 같은 도메인을 새로 시작한다.
  }, [ready, readOnlyProduct, productType, code, market, adapter, runDomain, stockInfoRetry]);

  // `product_type` 없는 직접 URL(`/markets?code=57JBHH`·`A01609`)·일반 종목은 느린 context-service
  // 4패널(`fetchStockInfo`)을 기다리지 않고 상품 판정 1건을 즉시 조회해 조회 전용이면 바로 잠근다.
  useEffect(() => {
    if (!ready || readOnlyProduct || productType) {
      setProductProbeError(null);
      return;
    }
    const controller = new AbortController();
    setProductProbeError(null);
    getDeskProductInfo(market, code, { signal: controller.signal })
      .then(productInfo => {
        if (controller.signal.aborted) return;
        // 주식·ETF 도 응답이 현재 (시장, 종목)과 일치하면 반영해 주문 패널 잠금을 풀고,
        // 조회 전용 상품이면 같은 응답으로 즉시 조회 전용으로 전환한다.
        // 일치하지 않는 응답은 잠금을 풀지 않고 확인 실패로 드러낸다(fail-closed).
        if (resolveConfirmedDeskProductType(market, code, undefined, productInfo) === undefined) {
          setProductProbeError("상품군을 확인하지 못했습니다");
          return;
        }
        setProductProbeError(null);
        setOverlay(prev => ({
          ...prev,
          stockInfo: prev.stockInfo
            ? { ...prev.stockInfo, productInfo }
            : { facts: [], financials: [], filings: [], reports: [], productInfo },
        }));
      })
      .catch(error => {
        if (controller.signal.aborted) return;
        setProductProbeError(errorMessage(error, "상품군 확인 실패"));
      });
    return () => controller.abort();
  }, [ready, readOnlyProduct, productType, market, code, productProbeRetry]);

  useEffect(() => {
    if (!equityReady) return;
    return runDomain("financials", adapter.fetchFinancials);
  }, [equityReady, adapter, runDomain]);

  useEffect(() => {
    if (!equityReady) return;
    return runDomain("agents", adapter.fetchAgents);
  }, [equityReady, adapter, runDomain]);

  useEffect(() => {
    if (!executionReady) return;
    return runDomain("account", adapter.fetchAccount);
  }, [executionReady, executionIdentity, adapter, runDomain]);

  useEffect(() => {
    if (!executionReady) return;
    return runDomain("orders", adapter.fetchOrders);
  }, [executionReady, executionIdentity, adapter, runDomain]);

  const checkOrders = useCallback(async (): Promise<DeskOrderCheckResult> => {
    if (!executionReady || !adapter.fetchOrders) return false;
    const scope = requestScope.current;
    const checkedSymbol = code;
    // 주문 내역 GET 과 무관하게 서버 대사를 함께 시작한다 — 둘 다 이 계좌·문맥 기준.
    const serverCheck = checkServerReconcile(checkedSymbol);
    try {
      clearSharedExecutionReads();
      const patch = await adapter.fetchOrders(makeCtx());
      const current = requestScope.current;
      if (scope.identity !== current.identity || scope.executionIdentity !== current.executionIdentity) return false;
      apply("orders", patch);
      const historyUnsupported = Array.isArray(patch.overlay.orders) && !patch.overlay.orderMeta?.authRequired &&
        patch.overlay.orderMeta?.pendingStatus?.phase !== "failed" &&
        patch.overlay.orderHistory?.phase === "unsupported";
      const localResult: DeskOrderCheckResult = historyUnsupported
        ? "history_unsupported"
        : !patch.retainOrders && Array.isArray(patch.overlay.orders) &&
          !patch.overlay.orderMeta?.authRequired &&
          patch.overlay.orderMeta?.pendingStatus?.phase !== "failed" &&
          patch.overlay.orderHistory?.phase === "live";
      // 주문 GET 200 이어도 서버에 잠금/연결 정지가 남아 있으면 자동 해제하지 않는다(D1).
      const server = await serverCheck;
      if (server === "locked") return "server_locked";
      return localResult;
    } catch (error) {
      if (scope.identity === requestScope.current.identity && scope.executionIdentity === requestScope.current.executionIdentity) fail("orders", error);
      return false;
    }
  }, [executionReady, adapter, makeCtx, apply, fail, code, checkServerReconcile]);

  // ── 체결통보 스트림(WS) — **계좌/모드 단위 1연결** ────────────────────
  // 종목·세션과 무관한 스트림이라 deps 에 code/session 이 없다(구
  // DomesticOrderActivityCard 와 동일 — 종목 필터링은 렌더 쪽 소관이고, 여기
  // 훅은 orders 목록에 orderNo 병합만 한다). adapter 가 deps 인 이유: 시장
  // 전환은 TR id 가 다른(H0STCNI*/H0GSCNI*) 다른 스트림이다.
  // **수신 전용** — 주문 전송/취소/정정 호출은 없다(S3 범위).
  useEffect(() => {
    if (
      !streamReady ||
      !adapter.openNoticeStream ||
      !authenticated ||
      !realtimeUserId ||
      executionBroker !== "kis"
    ) {
      applyNoticeStatus(false);
      return;
    }
    // 통보 TR id와 WS 프로토콜은 KIS 전용이다. 실행 브로커가 KIS가 아니면
    // 다른 브로커의 통보 코드를 추측해 구독하지 않고 주문 REST 폴만 유지한다.
    // 인증/모드/HTS ID/브로커를 React 상태에서 직접 읽으므로 로그아웃·재로그인·
    // 전환 때 이 effect 정리가 이전 연결을 닫고 새 문맥으로만 다시 연다.
    let cancelled = false;
    const scope = requestScope.current;
    const current = () => !cancelled && scope.executionIdentity === requestScope.current.executionIdentity;
    const close = adapter.openNoticeStream(
      { mode, realtimeUserId },
      (notice) => { if (current()) applyOrderNotice(notice); },
      (connected) => { if (current()) applyNoticeStatus(connected); },
    );
    return () => {
      cancelled = true;
      close();
      // 배지가 죽은 연결을 광고하지 않게 정리 시점에 내린다 — 시장 전환이면
      // 새 어댑터 스트림의 onStatus 가 다시 올린다.
      applyNoticeStatus(false);
    };
  }, [
    streamReady,
    adapter,
    authenticated,
    mode,
    realtimeUserId,
    executionBroker,
    executionIdentity,
    applyOrderNotice,
    applyNoticeStatus,
  ]);

  const live = useMemo<DeskLiveSnapshot>(() => {
    // 피드 자체의 단절/폐장은 게이트웨이 5초 `subscription` 이벤트로 온다 —
    // 이때는 이 브라우저 파이프가 붙어 있어도 연결 배지를 실시간으로 두지 않는다.
    const quoteFeedDown = Object.values(quoteStream.states ?? {}).some(
      (state) => state.subscription_state === "feed_disconnected" ||
        state.subscription_state === "closed_session",
    );
    return {
      ...liveState,
      // 현재 문맥 키의 안내를 렌더 시점에 고른다 — 문맥이 바뀐 첫 렌더에도 이전 문맥 안내가 보이거나 비지 않는다.
      tapeNote: tapeNoteOf(liveState.tapeNotes, streamContextKey),
      byCode: quoteStream.byCode,
      quoteStates: quoteStream.states,
      displayByCode: quoteStream.displayByCode,
      // 선택 종목 조회는 훅이 대신 한다 — 소비자가 어댑터 코드 정규화 규칙을
      // 알 필요가 없다(`normalizeCode` 는 어댑터 사정이다).
      selected: quoteStream.byCode[selectedCode] ?? null,
      sparkNote,
      // 숨김 cleanup 직후에도 이전 freshness state가 잠깐 남을 수 있으므로 화면에는
      // 즉시 false를 노출한다. 복귀 후 새 프레임/heartbeat가 다시 살린다.
      quoteStreamAlive: pageVisible && streamAlive.quote,
      // 연결 배지 전용 — 3초 체결 공백이 아니라 12초 파이프 생존과 피드 상태로 판정한다.
      quotePipeAlive: pageVisible && streamAlive.quotePipe && !quoteFeedDown,
      // 2초 프레임 공백은 보조 조회 조건이며 배지의 장애 증거가 아니다.
      bookStreamAlive: orderbookStreamReady && streamAlive.book,
      // 파이프 생존 + 실제 첫 수신 + 보조 조회 시각/내용의 대조로 배지를 정한다.
      bookPipeAlive: orderbookStreamReady && streamAlive.bookPipe,
      bookFrameSeen: orderbookStreamReady && liveState.bookReceivedOnConnection,
      bookPipeNote: orderbookStreamReady ? bookPipeNote : null,
      quoteLookupError: quoteLookupErrorFor(quoteStream, selectedCode),
      pendingCloseCodes: quoteStream.pendingCloseCodes,
      quoteBootstrapping: quoteStream.bootstrapping === true,
      ticks,
    };
  }, [
    liveState,
    streamContextKey,
    quoteStream.byCode,
    quoteStream.states,
    quoteStream.displayByCode,
    quoteStream.error,
    quoteStream.errorCodes,
    quoteStream.pendingCloseCodes,
    quoteStream.bootstrapping,
    selectedCode,
    streamAlive,
    ticks,
    sparkNote,
    pageVisible,
    orderbookStreamReady,
    bookPipeNote,
  ]);

  // 조회 전용 상품은 `DeskFeaturePanels.tsx` 를 건드리지 않고도 영구 스켈레톤이
  // 없도록 뉴스·AI 보고서를 빈 배열로 확정하고 재무를 숨긴다(첫 프레임부터).
  const displayedOverlay = useMemo(() => ({
    ...overlay,
    ...(readOnlyProduct ? { news: [], agentReports: [], financials: undefined } : {}),
    watchlist,
    ...(market === "kr" && !flowReady ? { flow: undefined, peers: undefined } : {}),
  }), [market, flowReady, overlay, watchlist, readOnlyProduct]);
  const displayedStatus = useMemo<DeskLiveStatus>(() => {
    const base = market === "kr" && !flowReady
      ? { ...status, flow: { origin: "sample" as const, idle: true } } : status;
    if (!readOnlyProduct) return base;
    return {
      ...base,
      hero: { origin: "sample", empty: true },
      candles: { origin: "sample", empty: true },
      orderbook: { origin: "sample", empty: true },
      tape: { origin: "sample", empty: true },
      intraday: { origin: "sample", empty: true },
      technical: { origin: "sample", empty: true },
      community: { origin: "sample", empty: true },
      news: { origin: "sample", empty: true },
      agents: { origin: "sample", empty: true },
      financials: { origin: "sample", empty: true },
    };
  }, [market, flowReady, status, readOnlyProduct]);
  return {
    entry,
    reportEntryDisplay,
    overlay: displayedOverlay,
    status: displayedStatus,
    live,
    selectIntradayHistoryDate,
    checkOrders,
    reconcile: reconcileView,
    retryStockInfo,
    productProbeError,
    retryProductInfo,
    retryCandles,
  };
}
