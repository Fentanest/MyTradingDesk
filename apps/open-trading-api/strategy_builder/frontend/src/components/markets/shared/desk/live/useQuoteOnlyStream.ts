"use client";

import {quoteMatchesVenue,preferQuoteObservation,quoteFallbackAllowed,quoteFallbackWindowOpen,mergeSecondaryObservation,withQuoteReference,withQuoteAxisProof} from "./quote-observation";

/**
 * 데스크·포트폴리오 공용 quote-only 스트림 store/hook.
 *
 * 새 프로토콜이나 새 SSE endpoint를 만들지 않고 각 시장 어댑터의 기존
 * `openQuoteStream`만 받는다. store는 보유 수량·평균단가를 전혀 모르며 가격
 * snapshot만 소유한다. 실시간 프레임은 현재 축과 정확히 같아야 한다.
 * 표시용 US snapshot은 원래 축/날짜를 유지한 마지막 관측을 받으며,
 * 요청 세션을 과거 프레임에 덧씌우지 않는다.
 *
 * 연결 정책은 page-level owner다. 데스크는 이 훅을 한 번, 포트폴리오는 시장별
 * 한 번(KR/US 합계 최대 두 번) 호출한다. 같은 화면 안에서 시장·세션·코드 집합이
 * 같으면 문자열 connection key가 유지돼 중복 연결이 생기지 않는다. 서로 다른
 * 페이지의 EventSource를 앱 전역 singleton으로 합치지는 않는다. 페이지 수명과
 * 인증/visibility 정리를 섞으면 한 화면의 unmount가 다른 화면 구독을 끊기 때문이다.
 */

import { screenText } from "@/lib/api/client";
import { normalizeDomesticStockCode } from "@/lib/domestic-stock-code";
import { useLayoutEffect, useRef, useState, useSyncExternalStore } from "react";
import {
  getLastKnownPrices,
  type DeskStreamDemand,
  type LastKnownPriceAxis,
  type LastKnownPricesResponse,
} from "@/lib/api/market";
import type { SessionAuthority } from "@/lib/api/session-authority";
import type { MarketId } from "../types";
import { marketRulesFor } from "./market-rules";
import { DESK_HTTP_TIMEOUT_MS, withDeskRequestTimeout } from "./request-timeout";
import { sameRealtimeState, toLastKnownQuoteSnapshot } from "./stream";
import type {
  DeskLiveAxis,
  DeskLiveQuoteFrame,
  DeskLiveQuoteSnapshot,
  DeskLiveSession,
  DeskLiveAdapter,
  DeskRealtimeStates,
} from "./types";

export type QuoteOnlySnapshot = {
  byCode: Record<string, DeskLiveQuoteSnapshot>;
  states?: DeskRealtimeStates;
  /** Display projection only; order/valuation owners continue to read byCode. */
  displayByCode?: Record<string, DeskLiveQuoteSnapshot>;
  lastFrameAt: number;
  /**
   * 정식(stored_only 아님) 시세 조회의 실패 사실. 저장값을 보여 주는 동안에도 화면에 함께 싣는다.
   * 저장값 조회 성공은 정식 조회가 회복됐다는 근거가 아니다. 실시간 연결 끊김은 이 값이 아니라
   * 소비자의 `onDown`(시세 상태)으로 전달된다.
   */
  error: string | null;
  /**
   * 종목별 시세 조회 실패 상태 — `error` 가 해당하는 종목.
   * 「정식 조회가 지금 실패 중」이라는 **조회에 관한 사실**이며 체결 수신과 무관하다.
   * [등록] 정식 조회 실패 → 그 조회의 요청 대상 종목 전부(과거 체결 이력과 무관), `fail`.
   * [해제] 그 종목을 포함한 정식 조회의 성공으로만(요청 대상만), `settleBootstrap`.
   *        체결 프레임(자기·다른 종목, 실제 체결·가격 전용 모두)은 지우지 않는다(`apply` 미접촉).
   * [목록 변경] 같은 시장·축·날짜면 새 목록과의 교집합을 보존, 문맥이 바뀌면 초기화, `reset`.
   * 화면은 `quoteLookupErrorFor` 로 선택 종목 기준으로 읽고, 문구 뒷부분은 `quoteLookupNotice` 가
   * 그 종목이 지금 표시하는 값의 종류로 정한다.
   */
  errorCodes: readonly string[];
  pendingCloseCodes?: readonly string[];
  /** Initial getLastKnownPrices bootstrap (stored-only + canonical) is in flight. */
  bootstrapping?: boolean;
  connectionKey: string;
};

export type QuoteOnlyStore = {
  subscribe: (listener: () => void) => () => void;
  getSnapshot: () => QuoteOnlySnapshot;
  reset: (connectionKey: string, pollIntervalMs?: number) => void;
  apply: (
    frames: readonly DeskLiveQuoteFrame[],
    axis: DeskLiveAxis | null,
    axisState: QuoteAxisState,
    now: number,
  ) => DeskLiveQuoteFrame[];
  applySnapshots: (
    quotes: readonly DeskLiveQuoteSnapshot[],
    axis: DeskLiveAxis | null,
    axisState: QuoteAxisState,
    connectionKey: string,
    displayOnly?: boolean,
  ) => number;
  applyStates: (states: DeskRealtimeStates, connectionKey: string) => void;
  /** 정식 조회 성공 — `codes`(그 조회의 요청 대상)만 실패에서 해제한다. */
  settleBootstrap: (connectionKey: string, codes: readonly string[]) => void;
  updateClosePending: (connectionKey: string, codes: readonly string[], pending: readonly string[]) => void;
  /** 정식 조회 실패 — `codes`(그 조회의 요청 대상, 생략 시 연결의 전 종목)를 실패로 등록한다. */
  fail: (error: string, codes?: readonly string[]) => void;
  /** 초기 부트스트랩 진행 상태 표시. */
  setBootstrapping: (connectionKey: string, bootstrapping: boolean) => void;
};

const EMPTY_QUOTE_ONLY_SNAPSHOT: QuoteOnlySnapshot = {
  byCode: {},
  displayByCode: {},
  lastFrameAt: 0,
  error: null,
  errorCodes: [],
  bootstrapping: false,
  connectionKey: "",
};

export const QUOTE_SNAPSHOT_POLL_MS=30_000;
/** regular_close_pending 종목은 정식 폴을 기다리지 않고 짧게 유한 재확인한다. */
export const QUOTE_PENDING_CLOSE_RETRY_MS = 2_500;
export const QUOTE_PENDING_CLOSE_MAX_RETRIES = 3;

const HIDDEN_VISIBILITY_STATE: DocumentVisibilityState = "hidden";

export type QuoteAxisState = "open" | "closed";

export type QuoteAxisContext = {
  axis: DeskLiveAxis | null;
  state: QuoteAxisState | null;
  tradingDate: string | null;
};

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

export function expectedQuoteAxis(
  market: MarketId,
  session: DeskLiveSession,
): DeskLiveAxis | null {
  return marketRulesFor(market).expectedAxis(session);
}

/**
 * 미장은 화면 탭이 아니라 서버 권위가 현재 quote 축을 정한다. 휴장에는 선택 UI를
 * 되살리지 않는다. 이 현재 축과 독립적으로 마지막 snapshot을 표시할 수 있다.
 * unknown 또는 만료 권위에서 브라우저 시계로 현재 축을 추측하지 않는다.
 */
export function quoteAxisContext(
  market: MarketId,
  session: DeskLiveSession,
  usAuthority?: Readonly<SessionAuthority>,
): QuoteAxisContext {
  return marketRulesFor(market).quoteAxisContext(session, usAuthority);
}

/** Server fact first; the legacy hardcoded fallback stays only for KR (state null). */
export function quoteBootstrapAxisState(context: QuoteAxisContext): QuoteAxisState {
  return context.state ?? "open";
}

/** KR keeps its inferred close state; US only trusts the server authority. */
export function quoteLiveAxisState(context: QuoteAxisContext, inferred: QuoteAxisState): QuoteAxisState {
  return context.state ?? inferred;
}

/** Live data is authorized only by the server's open session for US. KR keeps
 * its selected exchange axis (the branch has no server state to downgrade). */
export function quoteStreamAxis(
  market: MarketId,
  currentContext: QuoteAxisContext,
): DeskLiveAxis | null {
  return market === "us" && currentContext.state !== "open" ? null : currentContext.axis;
}

/** A frame may enter the chart/tape only with the approved axis. */
export function framesForApprovedAxis(
  frames: readonly DeskLiveQuoteFrame[],
  axis: DeskLiveAxis,
): DeskLiveQuoteFrame[] {
  return frames.filter(frame => frame.axis === axis);
}

function quoteSnapshot(frame: DeskLiveQuoteFrame): DeskLiveQuoteSnapshot {
  return {
    kind: "live_tick",
    code: frame.code,
    price: frame.price,
    change: frame.change,
    changeRate: frame.changeRate,
    open: frame.open, high: frame.high, low: frame.low, volume: frame.accVolume,
    strength: frame.strength,
    tradeTime: frame.tradeTime,
    ts: frame.ts,
    axis: frame.axis,
    tradingDate: frame.tradingDate,
    source: "ls_sse",
    priceDate: frame.tradingDate ?? "",
    // recv_ts(frame.ts)는 수신 시각이다. 원문 체결 시각 증거가 없으면 null을 보존한다.
    quotedAt: frame.tradeTs != null ? frame.tradeTs * 1_000 : null,
    observedAt: null,
    staleReason: "",
    durableAt: null,
  };
}

/** observed_at/durable_at은 복원 시각일 뿐 가격 시각이 아니므로 비교하지 않는다. */
export function quoteSnapshotAfter(
  candidate: DeskLiveQuoteSnapshot,
  current: DeskLiveQuoteSnapshot,
  axisState: QuoteAxisState,
): boolean {
  const barOrder=recordedBarAfter(candidate,current);if(barOrder!=null)return barOrder;
  // date-only와 timed 모두 시장 거래일을 먼저 비교한다.
  if (candidate.priceDate && current.priceDate && candidate.priceDate !== current.priceDate) {
    return candidate.priceDate > current.priceDate;
  }
  // 같은 거래일의 공식 종가 우선은 서버가 닫힘을 확정한 축에만 적용한다.
  if (
    axisState === "closed" && candidate.priceDate !== "" &&
    candidate.priceDate === current.priceDate &&
    (["daily_close", "daily_close_full"].includes(candidate.source) || ["daily_close", "daily_close_full"].includes(current.source))
  ) {
    return ["daily_close", "daily_close_full"].includes(candidate.source) && !["daily_close", "daily_close_full"].includes(current.source);
  }
  if (candidate.quotedAt != null && current.quotedAt != null) {
    if (candidate.quotedAt !== current.quotedAt) return candidate.quotedAt > current.quotedAt;
    if (candidate.kind !== current.kind) return candidate.kind === "live_tick";
    // 공급자가 초 단위 체결시각만 주므로 한 초 안의 여러 체결은 같은 quotedAt을
    // 갖는다. live_tick끼리는 openQuoteStream이 보존한 수신 순서에서 뒤 프레임을
    // 최신 값으로 삼는다. 더 이른 quotedAt만 역행으로 거부한다.
    return candidate.kind === "live_tick";
  }
  if (candidate.quotedAt != null && current.quotedAt == null) return true;
  if (candidate.quotedAt == null && current.quotedAt != null) return false;
  if (candidate.priceDate !== current.priceDate) return candidate.priceDate > current.priceDate;
  return candidate.kind === "live_tick" && current.kind !== "live_tick";
}

/** Prefer the requested source scope before comparing observation times. */
function recordedBarAfter(candidate:DeskLiveQuoteSnapshot,current:DeskLiveQuoteSnapshot):boolean|null {
 if(candidate.basisStart==null&&current.basisStart==null)return null;
 if(candidate.priceDate!==current.priceDate)return candidate.priceDate>current.priceDate;
 const a=candidate.basisStart??candidate.quotedAt??0,b=current.basisStart??current.quotedAt??0;
 if(a===b){if((candidate.quotedAt!=null)!==(current.quotedAt!=null))return candidate.quotedAt!=null;return candidate.basisStart!=null;}
 return a>b;
}

function requestedQuoteAfter(candidate: DeskLiveQuoteSnapshot, current: DeskLiveQuoteSnapshot, axis: DeskLiveAxis, state: QuoteAxisState) {
 if ((candidate.axis===axis)!==(current.axis===axis)) return candidate.axis===axis;
 return quoteSnapshotAfter(candidate,current,state);
}
function displayQuoteAfter(candidate:DeskLiveQuoteSnapshot,current:DeskLiveQuoteSnapshot,axis:DeskLiveAxis,state:QuoteAxisState,pollMs:number,authority?:Readonly<SessionAuthority>|null){
 const proof=candidate.requestedAxis===axis?candidate:current;
 return preferQuoteObservation(candidate,current,axis,pollMs,Date.now(),quoteFallbackAllowed(axis,proof,Date.now(),authority))??quoteSnapshotAfter(candidate,current,state);
}

function sameQuoteObservation(current: DeskLiveQuoteSnapshot, candidate: DeskLiveQuoteSnapshot): boolean {
  return current.axis === candidate.axis && current.priceDate === candidate.priceDate &&
    current.quotedAt === candidate.quotedAt && current.price === candidate.price && current.source === candidate.source &&
    (current.quotedAt != null || current.basisStart === candidate.basisStart);
}

function quoteBasis(quote: DeskLiveQuoteSnapshot) {
  const { referenceTradingDate, previousCloseDate, previousClose, change, changeRate } = quote;
  return { referenceTradingDate, previousCloseDate, previousClose, change, changeRate };
}

function withUpdatedQuoteBasis(current: DeskLiveQuoteSnapshot, candidate: DeskLiveQuoteSnapshot): DeskLiveQuoteSnapshot {
  if (candidate.previousClose == null || !Number.isFinite(candidate.previousClose) || candidate.previousClose <= 0) return current;
  const currentDate = current.previousCloseDate ?? "";
  const candidateDate = candidate.previousCloseDate ?? "";
  const fillsMissing = current.previousClose == null && candidateDate >= currentDate;
  const correctsBasis = candidateDate === currentDate && candidate.referenceTradingDate != null &&
    candidate.referenceTradingDate === current.referenceTradingDate &&
    (candidate.previousClose !== current.previousClose || candidate.change !== current.change || candidate.changeRate !== current.changeRate);
  if (candidateDate <= currentDate && !fillsMissing && !correctsBasis) return current;
  return {
    ...current,
    ...quoteBasis(candidate),
    referenceTradingDate: candidate.referenceTradingDate ?? current.referenceTradingDate,
  };
}

export function quoteSourceLabel(
  quote: Pick<DeskLiveQuoteSnapshot, "axis" | "source" | "priceDate" | "quotedAt" | "basisStart" | "basisSession" | "cacheObservedAt" | "basisMinutes" | "requestedAxisIncomplete"> | null | undefined,
  market: MarketId,
  requestedAxis?: DeskLiveAxis | null,
): string | null {
  if (!quote) return null;
  const labels: Partial<Record<DeskLiveAxis,string>> = {J:"KRX",NX:"NXT",UN:"통합",regular:"정규장",premarket:"프리마켓",after:"애프터",daytime:"주간"};
  const scope = requestedAxis !== undefined && quote.axis !== requestedAxis && quote.axis ? `${labels[quote.axis]}${quote.quotedAt!=null?" 체결":" 기록"} · ` : "";
  if(quote.requestedAxisIncomplete&&quote.quotedAt!=null){
    const when=new Intl.DateTimeFormat("ko-KR",{timeZone:marketRulesFor(market).timeZone,hour:"2-digit",minute:"2-digit",second:"2-digit",hourCycle:"h23"}).format(new Date(quote.quotedAt));
    return `${scope}${when}`;
  }
  if (quote.basisStart != null) {
    const when=new Intl.DateTimeFormat("ko-KR",{timeZone:marketRulesFor(market).timeZone,year:"numeric",month:"2-digit",day:"2-digit",hour:"2-digit",minute:"2-digit",second:"2-digit",hourCycle:"h23"}).format(new Date(quote.basisStart));
    const session=quote.basisSession==="after"?"장후 체결 · ":quote.basisSession==="premarket"?"장전 체결 · ":quote.basisSession==="daytime"?"주간 체결 · ":"";
    const observation=quote.cacheObservedAt==null?"":new Intl.DateTimeFormat("ko-KR",{timeZone:marketRulesFor(market).timeZone,year:"numeric",month:"2-digit",day:"2-digit",hour:"2-digit",minute:"2-digit",second:"2-digit",hourCycle:"h23"}).format(new Date(quote.cacheObservedAt));
    return `${scope}${session}${quote.basisMinutes??3}분봉 수신값 · ${when} ${market==="us"?"ET":"KST"}${observation?` · 관측 ${observation}`:""}`;
  }
  if (quote.source === "daily_observation" && quote.cacheObservedAt!=null) {
    const when=new Intl.DateTimeFormat("ko-KR",{timeZone:marketRulesFor(market).timeZone,year:"numeric",month:"2-digit",day:"2-digit",hour:"2-digit",minute:"2-digit",second:"2-digit",hourCycle:"h23"}).format(new Date(quote.cacheObservedAt));
    return `${scope}일봉 시세 · 관측 ${when} ${market==="us"?"ET":"KST"}`;
  }
  if (quote.source === "daily_observation") return `${scope}일봉 시세 · ${quote.priceDate || "거래일 없음"}`;
  if ((quote.source === "daily_close" || quote.source === "daily_close_full")) {
    return `${scope}${quote.source === "daily_close_full" ? "일봉 종가" : market === "kr" && quote.axis !== "J" ? "일봉 종가" : "정규장 종가"} · ${quote.priceDate || "거래일 없음"}`;
  }
  if (quote.quotedAt == null) return `${scope}시세 기준 · ${quote.priceDate || "거래일 미제공"} · 체결 시각 미제공`;
  let when = quote.priceDate;
  if (quote.quotedAt != null) {
    when = new Intl.DateTimeFormat("ko-KR", {
      timeZone: marketRulesFor(market).timeZone,
      year: "numeric", month: "2-digit", day: "2-digit",
      hour: "2-digit",
      minute: "2-digit",
      second: "2-digit",
      hourCycle: "h23",
    }).format(new Date(quote.quotedAt));
  }
  return `${scope}마지막 체결 · ${when} ${market === "us" ? "ET" : "KST"}`;
}

/** 정식 조회 실패 + 저장값 표시 중 문구(기존 문구). */
export const QUOTE_LOOKUP_FAILED_STORED = "시세 조회 실패 — 마지막 저장값을 표시 중";

function codesOf(connectionKey: string): string[] {
  return connectionKey.split(":").slice(4).join(":").split(",").filter(Boolean);
}

/** 한 종목의 정식 조회 실패 문구(그 종목이 실패 대상일 때만). */
export function quoteLookupErrorFor(snapshot: Pick<QuoteOnlySnapshot, "error" | "errorCodes">, code: string): string | null {
  return snapshot.error != null && snapshot.errorCodes.includes(code) ? snapshot.error : null;
}

/** 주기 재조회 여부. 정식 조회 실패가 남은 종목이 있으면 다른 종목 체결이 이어져도(lastFrameAt 최신)
 * 건너뛰지 않는다 — 다른 종목의 체결은 이 종목의 회복 근거가 아니다. */
export function quoteBootstrapDue(snapshot: Pick<QuoteOnlySnapshot, "errorCodes" | "lastFrameAt" | "pendingCloseCodes">, now: number): boolean {
  return Boolean(snapshot.pendingCloseCodes?.length) || snapshot.errorCodes.length > 0 || now - snapshot.lastFrameAt > 30_000;
}

export function createQuoteOnlyStore(authority:()=>Readonly<SessionAuthority>|null|undefined=()=>undefined): QuoteOnlyStore {
  const listeners = new Set<() => void>();
  let snapshot = EMPTY_QUOTE_ONLY_SNAPSHOT;
  let pollIntervalMs=0;
  const emit = () => listeners.forEach((listener) => listener());

  return {
    subscribe(listener) {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    getSnapshot: () => snapshot,
    reset(connectionKey, pollMs=0) {
      pollIntervalMs=pollMs;
      const codes = new Set(codesOf(connectionKey));
      // 같은 시장·축·날짜에서 목록만 바뀌면 남은 종목의 확인된 실패는 그대로 둔다(빠진 종목만 제거).
      const [prevMarket, prevAxis, , prevDate] = snapshot.connectionKey.split(":");
      const [nextMarket, nextAxis, , nextDate] = connectionKey.split(":");
      const sameContext = prevMarket === nextMarket && prevAxis === nextAxis && prevDate === nextDate;
      const sameScope = prevMarket === nextMarket && (nextMarket === "us" || prevAxis === nextAxis);
      const errorCodes = sameContext ? snapshot.errorCodes.filter(code => codes.has(code)) : [];
      snapshot = { ...EMPTY_QUOTE_ONLY_SNAPSHOT, connectionKey,
        errorCodes, error: errorCodes.length > 0 ? snapshot.error : null,
        pendingCloseCodes: sameContext ? snapshot.pendingCloseCodes?.filter(code => codes.has(code)) : undefined,
        displayByCode: sameScope ? Object.fromEntries(Object.entries(snapshot.displayByCode??{}).filter(([code])=>codes.has(code)).map(([code,quote])=>[code,{...quote,kind:"snapshot" as const,ts:0}])) : {},
        byCode: sameScope ? Object.fromEntries(Object.entries(snapshot.byCode).filter(([code]) => codes.has(code)).map(([code, quote]) => [code, { ...quote, kind: "snapshot" as const, ts: 0, source: quote.ts > 0 ? "feed_snapshot" : quote.source, staleReason: quote.staleReason || "last_observation" }])) : {},
      };
      emit();
    },
    apply(frames, axis, axisState, now) {
      if (!axis) return [];
      const accepted: DeskLiveQuoteFrame[] = [];
      const latest = { ...snapshot.byCode };
      const display={...snapshot.displayByCode};let displayChanged=false;
      for (const frame of frames) {
        if (!quoteFrameMatchesCurrentAxis(frame, axis)) continue;
        const candidate = quoteSnapshot(frame);
        const displayed=display[frame.code];
        if(!displayed||displayQuoteAfter(candidate,displayed,axis,axisState,pollIntervalMs,authority())){
          display[frame.code]={...withQuoteAxisProof(withQuoteReference(candidate,displayed),displayed),kind:"snapshot",ts:0};displayChanged=true;
        }
        const current = latest[frame.code];
        if (current && !requestedQuoteAfter(candidate, current, axis, axisState)) continue;
        latest[frame.code] = candidate;
        accepted.push(frame);
      }
      if (accepted.length === 0 && !displayChanged) return [];
      // 체결 프레임은 정식 조회 실패 표시를 지우지 않는다 — 그 표시는 조회에 관한 사실이다.
      snapshot = { ...snapshot, byCode: latest, displayByCode:display, lastFrameAt: accepted.length?now:snapshot.lastFrameAt };
      emit();
      return accepted;
    },
    applySnapshots(quotes, axis, axisState, connectionKey, displayOnly = false) {
      if (!axis || snapshot.connectionKey !== connectionKey) return 0;
      const latest = { ...snapshot.byCode };
      const display={...snapshot.displayByCode};let displayChanged=false;
      let accepted = 0;
      for (const candidate of quotes) {
        if (
          candidate.code.length === 0 || !quoteMatchesVenue(axis, candidate) ||
          !Number.isFinite(candidate.price) || !(candidate.price > 0)
        ) continue;
        const referenceDisplay=display[candidate.code];
        if (referenceDisplay) {
          const merged = sameQuoteObservation(referenceDisplay, candidate)
            ? withUpdatedQuoteBasis(referenceDisplay, candidate)
            : candidate.referenceTradingDate ? withQuoteReference(referenceDisplay, candidate) : referenceDisplay;
          if (merged !== referenceDisplay) {
            display[candidate.code] = merged;
            displayChanged = true;
          }
        }
        const previousDisplay=display[candidate.code];
        if(previousDisplay&&candidate.requestedAxis===axis&&(previousDisplay.requestedAxis!==axis||previousDisplay.requestedAxisOpen!==candidate.requestedAxisOpen||previousDisplay.requestedAxisDate!==candidate.requestedAxisDate||previousDisplay.requestedAxisStart!==candidate.requestedAxisStart)){
          display[candidate.code]={...previousDisplay,requestedAxis:axis,requestedAxisOpen:candidate.requestedAxisOpen,requestedAxisDate:candidate.requestedAxisDate,requestedAxisStart:candidate.requestedAxisStart};displayChanged=true;
        }
        const displayed=display[candidate.code];
        const adopted=!displayed||displayQuoteAfter(candidate,displayed,axis,axisState,pollIntervalMs,authority());
        if(adopted){
          const next = withQuoteAxisProof(withQuoteReference(candidate, displayed), displayed);
          display[candidate.code] = { ...next, ...(displayed && sameQuoteObservation(displayed, candidate) ? quoteBasis(displayed) : {}), kind: "snapshot", ts: 0 };
          displayChanged = true;
        }
        // 같은 종가를 유지하는 동안 보조 관측 줄이 사라지거나 되살아나지 않게
        // 병합한다. 단, 채택되지 않은 후보(지연 도착한 과거 종가)가 최신 실시간
        // 값(ls_sse/live_tick)에 과거 관측을 붙이면 안 된다 — 같은 관측일 때만
        // 병합하고, 실시간 값은 자기 관측만 유지한다.
        const kept=display[candidate.code];
        const preserves=adopted||(displayed?sameQuoteObservation(kept,candidate):false);
        const secondary=preserves
          ?mergeSecondaryObservation(referenceDisplay,candidate)
          :kept.secondaryObservation;
        if(kept.secondaryObservation!==secondary){
          display[candidate.code]={...kept,secondaryObservation:secondary};
          displayChanged = true;
        }
        if (displayOnly) continue;
        const current = latest[candidate.code];
        const mergedBasis = current && sameQuoteObservation(current, candidate) ? withUpdatedQuoteBasis(current, candidate) : undefined;
        if (current && !requestedQuoteAfter(candidate, current, axis, axisState)) {
          const next = mergedBasis && mergedBasis !== current ? mergedBasis : current;
          const mergeable=sameQuoteObservation(current,candidate)&&current.kind!=="live_tick"&&current.source!=="ls_sse";
          const nextSecondary = mergeable ? mergeSecondaryObservation(current, candidate) : current.secondaryObservation;
          if (next !== current || nextSecondary !== current.secondaryObservation) {
            latest[candidate.code] = nextSecondary === next.secondaryObservation ? next : { ...next, secondaryObservation: nextSecondary };
            accepted += 1;
          }
          continue;
        }
        const nextQuote = mergedBasis ? { ...candidate, ...quoteBasis(mergedBasis) }
          : current && current.axis === candidate.axis && current.priceDate === candidate.priceDate && current.price === candidate.price
          ? { ...candidate, changeRate: candidate.changeRate ?? current.changeRate, change: candidate.change ?? current.change }
          : candidate;
        const nextSecondary = mergeSecondaryObservation(current, candidate);
        latest[candidate.code] = nextSecondary === nextQuote.secondaryObservation ? nextQuote
          : { ...nextQuote, secondaryObservation: nextSecondary };
        accepted += 1;
      }
      if (accepted > 0 || displayChanged) {
        snapshot = { ...snapshot, byCode: latest, displayByCode:display };
        emit();
      }
      return accepted;
    },
    applyStates(states, connectionKey) {
      if (snapshot.connectionKey !== connectionKey) return;
      const previous = snapshot.states ?? {};
      if (Object.entries(states).every(([code, state]) => sameRealtimeState(previous[code], state))) return;
      snapshot = { ...snapshot, states: { ...previous, ...states } };
      emit();
    },
    settleBootstrap(connectionKey, codes) {
      if (snapshot.connectionKey !== connectionKey || snapshot.error == null) return;
      const succeeded = new Set(codes);
      const errorCodes = snapshot.errorCodes.filter(code => !succeeded.has(code));
      if (errorCodes.length === snapshot.errorCodes.length && errorCodes.length > 0) return;
      snapshot = { ...snapshot, errorCodes, error: errorCodes.length > 0 ? snapshot.error : null };
      emit();
    },
    updateClosePending(connectionKey, codes, pending) {
      if (snapshot.connectionKey !== connectionKey) return;
      const scope = new Set(codes);
      const next = [...(snapshot.pendingCloseCodes ?? []).filter(code => !scope.has(code)), ...pending];
      if (next.join(",") === (snapshot.pendingCloseCodes ?? []).join(",")) return;
      snapshot = { ...snapshot, pendingCloseCodes: next };
      emit();
    },
    fail(error, codes) {
      // 요청 대상 종목 전부를 등록한다(과거 체결 이력으로 빼지 않는다). 이미 등록된 종목은 그대로 둔다.
      const connection = codesOf(snapshot.connectionKey);
      const requested = new Set(codes ?? connection);
      const errorCodes = connection.length > 0
        ? connection.filter(code => requested.has(code) || snapshot.errorCodes.includes(code))
        : Array.from(new Set([...snapshot.errorCodes, ...requested]));
      const pendingCloseCodes = snapshot.pendingCloseCodes?.filter(code => !requested.has(code));
      if (snapshot.error === error && errorCodes.join(",") === snapshot.errorCodes.join(",") &&
          pendingCloseCodes?.length === snapshot.pendingCloseCodes?.length) return;
      snapshot = { ...snapshot, error, errorCodes, pendingCloseCodes };
      emit();
    },
    setBootstrapping(connectionKey, bootstrapping) {
      if (snapshot.connectionKey !== connectionKey) return;
      if (Boolean(snapshot.bootstrapping) === bootstrapping) return;
      snapshot = { ...snapshot, bootstrapping };
      emit();
    },
  };
}

/** The hook's actual display bootstrap, also used by the closed-feed regression.
 * Current-session frame filters belong to live events, not these snapshots. */
export function applyDisplayQuoteBootstrap(
  store: QuoteOnlyStore, response: LastKnownPricesResponse, market: MarketId,
  quoteContext: QuoteAxisContext, connectionKey: string,
): QuoteAxisState {
  const quotes = response.quotes
    .map((quote) => toLastKnownQuoteSnapshot(quote, market))
    .filter((quote): quote is DeskLiveQuoteSnapshot => quote != null && quoteMatchesVenue(quoteContext.axis, quote));
  const axisState = quoteContext.state ?? (
    quotes.some((quote) => (quote.source === "daily_close" || quote.source === "daily_close_full")) ? "closed" : "open"
  );
  store.applySnapshots(quotes, quoteContext.axis, quoteBootstrapAxisState(quoteContext), connectionKey);
  // 저장값(stored_only) 응답은 값만 복원한다. 정식 조회의 실패/회복 판정 근거가 아니다.
  if (response.stored_only) return axisState;
  // 성공·실패 모두 그 조회의 요청 대상 범위로만 판정한다. 표식이 없으면(직접 만든 응답)
  // 실패는 연결 전 종목, 성공은 응답에 실린 종목으로 좁게 본다.
  const failed = response.query_failed || response.status === "error";
  const scope = response.requested_codes ?? (failed ? codesOf(connectionKey) : quotes.map(quote => quote.code));
  const pendingScope = response.requested_codes ?? response.quotes.map(quote => quote.symbol);
  const inScope = new Set(pendingScope);
  const pending = response.quotes.filter(quote => quote.price === null &&
    quote.daily_close_reason === "regular_close_pending" && inScope.has(quote.symbol)).map(quote => quote.symbol);
  const completeFor = (codes: readonly string[]) =>
    codes.length > 0 && codes.every(code => store.getSnapshot().byCode[code]?.price > 0);
  // Per-symbol lookup outcomes are fail-closed: only an explicit
  // query_failed === false row confirms that symbol's lookup succeeded.
  const rowSucceeded = new Set<string>();
  const rowFailed = new Set<string>();
  for (const quote of response.quotes) {
    if (!marketRulesFor(market).lastKnownCodeAccepted(quote.symbol)) continue;
    const code = market === "kr"
      ? normalizeDomesticStockCode(quote.symbol)
      : quote.symbol.trim().toUpperCase();
    if (!code) continue;
    if (quote.query_failed === false) rowSucceeded.add(code);
    else if (quote.query_failed === true) rowFailed.add(code);
  }
  if (failed) {
    // An explicit per-row success releases only that symbol from the batch
    // failure; status:"error" (HTTP 502) and missing/true row flags stay failed.
    const confirmed = response.status === "error"
      ? new Set<string>()
      : new Set(scope.filter(code => rowSucceeded.has(code) && !rowFailed.has(code)));
    const succeededScope = scope.filter(code => confirmed.has(code));
    const failedScope = scope.filter(code => !confirmed.has(code));
    if (succeededScope.length > 0) store.settleBootstrap(connectionKey, succeededScope);
    if (failedScope.length > 0) {
      store.fail(completeFor(failedScope) ? QUOTE_LOOKUP_FAILED_STORED : "시세 조회 지연", failedScope);
    }
  } else {
    // Even when the top-level flag is false, a row marked query_failed:true is
    // never settled and stays registered as a failure.
    const connectionCodes = new Set(codesOf(connectionKey));
    const extraRowFailures = [...rowFailed].filter(code => !scope.includes(code) && connectionCodes.has(code));
    const failedScope = [...new Set([...scope.filter(code => rowFailed.has(code)), ...extraRowFailures])];
    const succeededScope = scope.filter(code => !rowFailed.has(code));
    if (succeededScope.length > 0) store.settleBootstrap(connectionKey, succeededScope);
    if (failedScope.length > 0) {
      store.fail(completeFor(failedScope) ? QUOTE_LOOKUP_FAILED_STORED : "시세 조회 지연", failedScope);
    }
  }
  store.updateClosePending(connectionKey, pendingScope, pending);
  return axisState;
}

function quoteFrameMatchesCurrentAxis(
  frame: DeskLiveQuoteFrame,
  axis: DeskLiveAxis,
): boolean {
  return frame.axis === axis && frame.code.length > 0 &&
    Number.isFinite(frame.price) && frame.price > 0;
}

function quoteFramesForCurrentAxis(
  frames: readonly DeskLiveQuoteFrame[],
  axis: DeskLiveAxis | null,
): DeskLiveQuoteFrame[] {
  if (!axis) return [];
  return frames.filter((frame) => quoteFrameMatchesCurrentAxis(frame, axis));
}


export function useQuoteOnlyStream({
  market,
  session,
  codes,
  selectedCode,
  deskDemand,
  timeframe = "1m",
  pollIntervalMs = 0,
  usAuthority,
  enabled,
  openStream,
  onFrames,
  onRawFrames,
  onDown,
  onHeartbeat,
  onDisconnect,
}: {
  market: MarketId;
  session: DeskLiveSession;
  codes: readonly string[];
  selectedCode?: string;
  deskDemand?: DeskStreamDemand;
  timeframe?: string;
  pollIntervalMs?: number;
  /** Server-owned US session/calendar authority. Missing/expired stays unavailable. */
  usAuthority?: Readonly<SessionAuthority>;
  enabled: boolean;
  openStream?: DeskLiveAdapter["openQuoteStream"];
  /** Current-axis trade frames in source arrival order; independent of quote-store adoption. */
  onFrames?: (frames: DeskLiveQuoteFrame[], syncedAt: string) => void;
  /** Raw self-described frames before the current-session quote filter. */
  onRawFrames?: (frames: DeskLiveQuoteFrame[], syncedAt: string) => void;
  onDown?: (error: string) => void;
  /** 파이프 생존 신호 — 체결 프레임이 끊겨도 하트비트로 갱신된다. */
  onHeartbeat?: () => void;
  /** SSE 첫 `onerror` — 파이프 생존 즉시 해제. */
  onDisconnect?: () => void;
}): QuoteOnlySnapshot {
  const codesKey = Array.from(new Set(codes.filter(Boolean))).sort().join(",");
  const currentContext = quoteAxisContext(market, session, usAuthority);
  // A regular request can bootstrap the latest display observation even when
  // session authority is unavailable. It never authorizes live/order frames.
  const quoteContext = market === "us" && !currentContext.axis
    ? { ...currentContext, axis: "regular" as const } : currentContext;
  const connectionKey = `${market}:${quoteContext.axis ?? session}:${quoteContext.state ?? "bootstrap"}:${quoteContext.tradingDate ?? ""}:${codesKey}`;
  // The store is created once; the provider reads the latest server authority so
  // the KR fallback window follows authority expiry without recreating the store.
  const authorityRef = useRef<Readonly<SessionAuthority> | undefined>(usAuthority);
  useLayoutEffect(() => {
    authorityRef.current = usAuthority;
  }, [usAuthority]);
  const [store] = useState(() => createQuoteOnlyStore(() => authorityRef.current));
  const snapshot = useSyncExternalStore(
    store.subscribe,
    store.getSnapshot,
    () => EMPTY_QUOTE_ONLY_SNAPSHOT,
  );
  const pageVisible = useSyncExternalStore(
    subscribePageVisibility,
    getPageVisibleSnapshot,
    getServerPageVisibleSnapshot,
  );

  const streamOptionRef = useRef({ selectedCode, timeframe, deskDemand });
  useLayoutEffect(() => {
    streamOptionRef.current = { selectedCode, timeframe, deskDemand };
  }, [selectedCode, timeframe, deskDemand]);
  const scopeGen = useRef(0);
  useLayoutEffect(() => {
    if (store.getSnapshot().connectionKey !== connectionKey) store.reset(connectionKey,pollIntervalMs);
    if (!enabled || !pageVisible || !openStream || !codesKey) return;
    const streamCodes = codesKey.split(",");
    const streamOptions = streamOptionRef.current;
    const primary =
      streamOptions.selectedCode && streamCodes.includes(streamOptions.selectedCode) ? streamOptions.selectedCode : streamCodes[0];
    const bootstrapAxis = quoteContext.axis;
    if (!bootstrapAxis) return;
    // Live data is authorized only by the server's open session for US. KR has
    // no server state on this branch, so its approved exchange axis is enough.
    const liveAxis = quoteStreamAxis(market, currentContext);
    const apiAxis: LastKnownPriceAxis = bootstrapAxis === "J" ? "krx"
      : bootstrapAxis === "NX" ? "nxt"
        : bootstrapAxis === "UN" ? "unified" : bootstrapAxis;
    const abort = new AbortController();
    const generation = ++scopeGen.current;
    const stopped = () => abort.signal.aborted || scopeGen.current !== generation;
    let bootstrapTask: Promise<void> | null = null;
    let initialBootstrapSettled = false;
    let pendingRetryTimer: number | null = null;
    let pendingRetryCount = 0;
    const clearPendingRetry = () => {
      if (pendingRetryTimer != null) {
        window.clearTimeout(pendingRetryTimer);
        pendingRetryTimer = null;
      }
    };
    const schedulePendingRetry = () => {
      if (stopped()) return;
      const current = store.getSnapshot();
      if (!current.pendingCloseCodes?.length) {
        pendingRetryCount = 0;
        clearPendingRetry();
        return;
      }
      if (pendingRetryCount >= QUOTE_PENDING_CLOSE_MAX_RETRIES || pendingRetryTimer != null) return;
      pendingRetryTimer = window.setTimeout(() => {
        pendingRetryTimer = null;
        if (stopped()) return;
        const latest = store.getSnapshot();
        if (!latest.pendingCloseCodes?.length) {
          pendingRetryCount = 0;
          return;
        }
        pendingRetryCount += 1;
        void bootstrap();
      }, QUOTE_PENDING_CLOSE_RETRY_MS);
    };
    // 국장은 별도 프런트 권위 DTO가 없다. include_stale 응답의 daily_close는
    // 닫힘의 충분한 증거이고, 그 외에는 실제 시각 순서를 유지한다.
    let inferredAxisState: QuoteAxisState = quoteContext.state ?? "open";
    const runBootstrap = async (requestSignal: AbortSignal) => {
      // Restore durable observations before optional live/history reads can stall.
      try {
        const stored = await getLastKnownPrices(streamCodes,market,apiAxis,{signal:requestSignal,storedOnly:true,pollIntervalMs:QUOTE_SNAPSHOT_POLL_MS,chartPollIntervalMs:pollIntervalMs});
        if (stopped()) return;
        inferredAxisState=applyDisplayQuoteBootstrap(store,stored,market,quoteContext,connectionKey);
      } catch (error) {
        if (stopped() || abort.signal.aborted) return;
        if (requestSignal.aborted) throw error;
      }
      const response = await getLastKnownPrices(streamCodes, market, apiAxis, {
        signal: requestSignal, pollIntervalMs:QUOTE_SNAPSHOT_POLL_MS, chartPollIntervalMs:pollIntervalMs,
      });
      if (stopped()) return;
      inferredAxisState = applyDisplayQuoteBootstrap(store, response, market, quoteContext, connectionKey);
    };
    const bootstrap = () => {
      if (stopped()) return Promise.resolve();
      if (bootstrapTask) return bootstrapTask;
      // A stalled quote lookup must not keep the header/quote slot pending forever.
      bootstrapTask = withDeskRequestTimeout(
        abort.signal,
        signal => runBootstrap(signal),
        DESK_HTTP_TIMEOUT_MS,
      ).catch((error) => {
        if (stopped() || abort.signal.aborted) return;
        // 저장값이 이미 다 있어도 조회 실패는 지우지 않는다 — 값은 그대로 두고 실패 사실을 함께 싣는다.
        const complete = streamCodes.every(code=>store.getSnapshot().byCode[code]?.price>0);
        store.fail(complete ? QUOTE_LOOKUP_FAILED_STORED
          : screenText(error instanceof Error ? error.message : "", "마지막 체결 조회 실패"), streamCodes);
      }).finally(() => {
        bootstrapTask = null;
        if (stopped()) return;
        schedulePendingRetry();
        if (!initialBootstrapSettled) {
          initialBootstrapSettled = true;
          store.setBootstrapping(connectionKey, false);
        }
      });
      return bootstrapTask;
    };
    store.setBootstrapping(connectionKey, true);
    void bootstrap();
    let closeStream: (() => void) | null = null;
    if (liveAxis) {
      const approvedAxis = liveAxis;
      closeStream = openStream(
        { code: primary, session: approvedAxis, timeframe: streamOptions.timeframe, codes: streamCodes, deskDemand: streamOptions.deskDemand, signal: abort.signal },
        (frames, syncedAt) => {
          if (stopped()) return;
          onRawFrames?.(framesForApprovedAxis(frames, approvedAxis), syncedAt);
          const scoped = marketRulesFor(market).frameScope === "trading-date"
            ? frames.filter((frame) => quoteContext.tradingDate != null && frame.tradingDate === quoteContext.tradingDate)
            : frames;
          const tapeFrames = quoteFramesForCurrentAxis(scoped, approvedAxis);
          const before = store.getSnapshot().byCode;
          const accepted = store.apply(tapeFrames, approvedAxis, quoteLiveAxisState(quoteContext, inferredAxisState), Date.now());
          if (
            marketRulesFor(market).reopenClosedAxisOnNewDay && inferredAxisState === "closed" &&
            accepted.some((frame) => {
              const prior = before[frame.code];
              return prior?.source === "daily_close" && Boolean(frame.tradingDate) &&
                Boolean(prior.priceDate) && (frame.tradingDate as string) > prior.priceDate;
            })
          ) {
            // 새 거래일의 첫 실제 체결은 닫힌 전 거래일 종가를 이긴 뒤 열린 축으로 전환한다.
            inferredAxisState = "open";
          }
          // 현재가 store는 역행 프레임을 거를 수 있지만 체결 테이프는 현재 축의
          // 원문 체결을 수신 순서대로 모두 소비해야 한다(같은 초 복수 체결 포함).
          if (tapeFrames.length > 0) onFrames?.(tapeFrames, syncedAt);
        },
        (error) => {
          if (stopped()) return;
          // 연결 끊김은 onDown(시세 상태)으로만 알린다. store.error 는 정식 조회 실패 전용이라
          // 여기서 섞으면 재연결 백오프마다 조회 성공이 지우고 다음 끊김이 다시 세워 문구가 흔들린다.
          onDown?.(error);
          void bootstrap();
        },
        (frames) => {
          if (stopped()) return;
          store.applySnapshots(framesForApprovedAxis(frames, approvedAxis).map(frame => ({
            ...quoteSnapshot(frame), kind: "snapshot", ts: 0, source: "feed_snapshot",
            staleReason: "last_known_snapshot",
          })), approvedAxis, inferredAxisState, connectionKey, true);
        },
        (states) => { if (!stopped()) store.applyStates(states, connectionKey); },
        () => { if (!stopped()) onHeartbeat?.(); },
        () => { if (!stopped()) onDisconnect?.(); },
      );
    }
    const refresh = window.setInterval(() => {
      const snapshot=store.getSnapshot();
      const closed=quoteContext.state==="closed"||!quoteFallbackWindowOpen(bootstrapAxis,Date.now(),authorityRef.current)
        ||streamCodes.some(code=>snapshot.displayByCode?.[code]?.requestedAxisOpen===false);
      // main: 닫힌 축은 주기마다 다시 확인. 이 브랜치: 정식 조회 실패가 남은 종목이 있으면 다른 종목 체결이
      // 최신이어도 건너뛰지 않는다(quoteBootstrapDue — 실패가 없으면 기존 30초 규칙과 같다).
      if (closed || quoteBootstrapDue(snapshot, Date.now())) void bootstrap();
    }, QUOTE_SNAPSHOT_POLL_MS);
    return () => {
      clearPendingRetry();
      window.clearInterval(refresh);
      scopeGen.current += 1;
      abort.abort();
      closeStream?.();
      // An aborted bootstrap never reaches its own finally; clear the flag so a
      // stopped/muted stream cannot leave the quote slot pending forever.
      if (!initialBootstrapSettled) store.setBootstrapping(connectionKey, false);
    };
  }, [
    codesKey,
    connectionKey,
    enabled,
    market,
    onDown,
    onFrames,
    onRawFrames,
    onHeartbeat,
    onDisconnect,
    openStream,
    pageVisible,
    session,
    store,
    pollIntervalMs,
    currentContext.axis,
    currentContext.state,
    quoteContext.axis,
    quoteContext.state,
    quoteContext.tradingDate,
  ]);

  if (!enabled || snapshot.connectionKey !== connectionKey) return EMPTY_QUOTE_ONLY_SNAPSHOT;
  return snapshot;
}
