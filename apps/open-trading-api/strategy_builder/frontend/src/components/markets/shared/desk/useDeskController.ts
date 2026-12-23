"use client";

import { orderbookScope, type OrderbookEvidence } from "./live/orderbook-evidence";

import { auctionPresentation } from "./live/auction";
import { mergeDeskOrderbook } from "./live/orderbook";

/**
 * 국장·미장 데스크가 공유하는 화면 상태와 라이브 조합 계층.
 *
 * 데스크톱/모바일 표현 셸은 이 훅 바깥에서 갈리며, 라이브 데이터와 주문
 * controller는 화면당 한 번만 마운트한다. 세션·선택 종목·기간과 스트림/폴
 * 병합 우선순위를 이곳에 모아 두 셸이 서로 다른 시장 문맥을 만들지 않게 한다.
 */

import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import type { ViewportMode } from "@/hooks/useViewportMode";
import { usSessionDeskId } from "@/components/markets/shared/us-session";
import {
  SessionAuthorityLifetime,
  advanceDisplayAuthority,
  receiveDisplaySessionAuthority,
  sessionAuthorityRefreshDue,
  type ActiveSession,
  type AuthorityExchange,
  type AuthorityResult,
} from "@/lib/api/session-authority";
import {
  type DeskOrderController,
  type DeskPrefillRequest,
  useDeskOrderController,
} from "./DeskTradePanel";
import { type DeskSlotStatus } from "./DeskEmptyState";
import { presentationForMarket } from "./presentation";
import {
  DESK_LIVE_DOMAIN_LABELS,
  useDeskLiveData,
  type DeskLiveDomain,
  type DeskLiveDomainStatus,
} from "./live";
import type {
  DeskFinancials,
  DeskInstrument,
  DeskOrderbookMeta,
  DeskTabId,
  MarketId,
} from "./types";
import { deskOrderEventPrice, sessionAuthorityGatesPrice } from "./live/order-event-price";
import { usCurrentQuoteAxis, usQuoteSampleCurrent } from "./live/us-watchlist";
import { revalueDeskPortfolio } from "./live/account-live";
import {quoteMatchesVenue} from "./live/quote-observation";
import { chooseDisplayedQuote,polledQuoteObservation,chartQuoteObservation,displayedQuoteSourceLabel,formatSecondaryQuoteLabel,quoteLabelWithLookupError,quoteLookupNotice } from "./live/quote-display-time";
import { intradayQuoteBasis } from "./live/today-intraday";
import { deskSummary } from "./desk-summary";
import { outsideNames } from "./outside-names";
import type { DeskLiveQuoteSnapshot, DeskRealtimeState, DeskWatchlistInstrument } from "./live/types";
import { ladderSpread } from "./live/orderbook";
import { deskLiveAdapterFor } from "./live/registry";
import { KrAuthoritySupplement, shouldQueryKrSupplement } from "./live/kr-authority-supplement";
import { inferDeskProductType, isReadOnlyDeskProduct, resolveConfirmedDeskProductType, resolveDiscoveredReadOnlyProductType } from "@/lib/desk-product";
import type { DeskProductInfo, DeskProductType } from "@/lib/api/product-info";

export function chooseDeskDisplayedQuote(...[live, item, market, axis, pollMs, chart, now, authority]: Parameters<typeof chooseDisplayedQuote>) {
  if (!axis || market === "us") return chooseDisplayedQuote(live, item, market, axis, pollMs, chart, now, authority);
  const polled = polledQuoteObservation(item, market);
  return chooseDisplayedQuote(
    live && quoteMatchesVenue(axis, live) ? live : null,
    polled && quoteMatchesVenue(axis, polled) ? item : undefined,
    market, axis, pollMs, chart && quoteMatchesVenue(axis, chart) ? chart : null, now, authority,
  );
}

/** `useDeskLiveData`의 미구현 도메인 사유 식별 조각. */
const MISSING_DOMAIN_MARK = "이 시장은 지원하지 않습니다";
const REGULAR_CLOSE_PENDING_LABEL = "종가 확인 중";

function toSlotStatus(s: DeskLiveDomainStatus | undefined): DeskSlotStatus {
  if (!s) return { phase: "pending" };
  if (s.empty) return { phase: "empty" };
  if (s.idle) return { phase: "idle" };
  if (s.loading) return { phase: "pending", reason: s.loadingNote ?? "조회 중" };
  if (s.origin === "live") return { phase: "live", reason: s.error };
  if (!s.error) return { phase: "pending" };
  return s.error.includes(MISSING_DOMAIN_MARK)
    ? { phase: "unsupported", reason: s.error }
    : { phase: "failed", reason: s.error };
}

export function composeDeskQuoteSlot({
  closePending,
  quoteBootstrapping,
  livePrice,
  base,
  quoteNotice,
  sparkNote,
}: {
  closePending?: boolean;
  quoteBootstrapping: boolean;
  livePrice: number | null;
  base: DeskSlotStatus;
  quoteNotice?: string | null;
  sparkNote?: string | null;
}): DeskSlotStatus {
  if (closePending) return { phase: "pending", reason: REGULAR_CLOSE_PENDING_LABEL };
  // Bootstrap only holds the slot pending while there is no displayable quote;
  // once a real/last-known/chart observation exists the slot must leave pending.
  if (quoteBootstrapping && livePrice == null) return { phase: "pending", reason: "시세 확인 중" };
  const notes = [base.reason, quoteNotice, sparkNote]
    .filter((note, index, all): note is string => Boolean(note) && all.indexOf(note) === index);
  if (notes.length === 0 || (notes.length === 1 && notes[0] === base.reason)) return base;
  return { ...base, reason: notes.join(" · ") };
}

/** Compatibility guard: some test doubles replace this module without the new
 * helper. They only feed results without a handoff, where the pre-handoff
 * expiry rule is identical, so the fallback never hides a handoff in product
 * code. */
function advanceDisplay(result: AuthorityResult, now: number, clockAnomaly: boolean): AuthorityResult {
  if (typeof advanceDisplayAuthority === "function") return advanceDisplayAuthority(result, now, clockAnomaly);
  return result.state === "available" && (clockAnomaly || now >= result.expiresMono)
    ? { state: "unavailable", reason: "authority_expired" }
    : result;
}

function asFullFinancials(
  partial: Partial<DeskFinancials> | undefined,
): DeskFinancials | undefined {
  if (!partial) return undefined;
  if (
    !partial.ratioSeries ||
    !partial.absoluteSeries ||
    !partial.granularities ||
    !partial.unitLabel ||
    !partial.byPeriod ||
    !partial.fiveYear
  ) {
    return undefined;
  }
  return partial as DeskFinancials;
}

/** US authority vocabularies map to the shared desk tab ids. */
function usAuthoritySessionId(value: ActiveSession | null | undefined): string | null {
  return value === "daytime" || value === "premarket" || value === "regular" || value === "after"
    ? usSessionDeskId(value)
    : null;
}

/** KR desk tab ids are exchange axes; the selected tab owns one exchange. */
function krAuthoritySessionId(exchange: AuthorityExchange | null): "J" | "NX" | "UN" | null {
  return exchange === "KRX" ? "J" : exchange === "NXT" ? "NX" : exchange === "UN" ? "UN" : null;
}

function matchProductInfo(market: string, selected: string, info?: DeskProductInfo | null): DeskProductInfo | null {
  if (!info || info.market !== market) return null;
  return info.symbol.trim().toUpperCase() === selected.trim().toUpperCase() ? info : null;
}

export function useDeskController(
  market: MarketId,
  {
    keyboardShortcuts = true,
    viewportMode = "desktop",
    initialCode = "",
    initialProductType,
  }: {
    keyboardShortcuts?: boolean;
    viewportMode?: ViewportMode;
    initialCode?: string;
    /** URL 직접 진입 시 첫 프레임부터 확정된 상품군(깜빡임 0). */
    initialProductType?: DeskProductType;
  } = {},
) {
  const presentation = presentationForMarket(market);
  const adapter = deskLiveAdapterFor(presentation.id);
  const rules = adapter.rules;
  const initialReadOnly = isReadOnlyDeskProduct(initialProductType ?? inferDeskProductType(presentation.id, initialCode));
  const minuteIntent = useRef(0);
  const [selected, setSelectedState] = useState(initialCode);
  const [selectedProductType, setSelectedProductType] = useState<DeskProductType | undefined>(
    () => initialProductType ?? inferDeskProductType(presentation.id, initialCode),
  );
  const setSelected = useCallback((value:string)=>{minuteIntent.current=performance.now();setSelectedState(value);},[]);
  const [selectedExchange, setSelectedExchange] = useState<AuthorityExchange | null>(null);
  useEffect(() => {
    if (initialCode) {
      setSelected(initialCode);
      setSelectedExchange(null);
    }
    setSelectedProductType(initialProductType ?? inferDeskProductType(presentation.id, initialCode));
  }, [initialCode, initialProductType]);
  const [tab, setTab] = useState<DeskTabId>(() => initialReadOnly ? "info" : "chart");
  const [entryVisible, setEntryVisible] = useState(viewportMode !== "mobile");
  useEffect(() => { setEntryVisible(viewportMode !== "mobile"); }, [viewportMode]);
  const [timeframe, setTimeframeState] = useState("D");
  const setTimeframe = useCallback((value:string)=>{minuteIntent.current=performance.now();setTimeframeState(value);},[]);
  const [selectedSession, setSessionState] = useState(() => rules.initialSession(presentation.defaultSession));
  const setSession = useCallback((value:string)=>{minuteIntent.current=performance.now();setSessionState(value);},[]);
  const [feedEnabled, setFeedEnabled] = useState(true);
  const [filterVisible, setFilterVisible] = useState(false);
  const [filter, setFilter] = useState("");
  // 브로커 변경 직후 한 프레임 동안 어댑터를 끊어 계좌·주문을 포함한 모든
  // 도메인이 새 X-Execution-Broker 문맥으로 즉시 재조회되게 한다.
  const handleBrokerChange = useCallback(() => {
    if (!feedEnabled) return;
    setFeedEnabled(false);
    window.setTimeout(() => setFeedEnabled(true), 0);
  }, [feedEnabled]);

  // 미장 안내 배지(블루오션 시세 미제공 구간)가 읽는 데스크 시계. **새 타이머를
  // 만들지 않고** 아래 세션 권위 1초 tick 을 그대로 쓴다. 국장 데스크는 이
  // 시계를 쓰지 않으므로 갱신하지 않는다(불필요한 1초 리렌더 금지).
  // 초기값은 0 — 서버 렌더와 클라이언트 첫 렌더가 같은 HTML 이 되게 한다.
  const [clockMs, setClockMs] = useState(0);
  const [authorityLifetime] = useState(() => new SessionAuthorityLifetime(undefined, undefined, undefined, receiveDisplaySessionAuthority));
  const authorityExchange: AuthorityExchange | null = rules.authorityExchange(selected, selectedExchange, selectedSession);
  const [authoritySnapshot, setAuthoritySnapshot] = useState<{
    exchange: AuthorityExchange | null; result: AuthorityResult; orderResult: AuthorityResult;
  }>({ exchange: null, result: { state: "unavailable", reason: "not_requested" }, orderResult: { state: "unavailable", reason: "not_requested" } });
  const authorityResult: AuthorityResult = authoritySnapshot.exchange === authorityExchange
    ? authoritySnapshot.result
    : { state: "unavailable", reason: authorityExchange ? "not_requested" : "selected_exchange_unknown" };
  if (authoritySnapshot.exchange !== authorityExchange) {
    setAuthoritySnapshot({ exchange: authorityExchange, result: authorityResult, orderResult: { state: "unavailable", reason: "selected_exchange_changed" } });
  }
  useEffect(() => {
    if (!rules.requiresSessionAuthority) return;
    authorityLifetime.reset();
    if (!authorityExchange) {
      setAuthoritySnapshot({ exchange: null, result: { state: "unavailable", reason: "selected_exchange_unknown" }, orderResult: { state: "unavailable", reason: "selected_exchange_unknown" } });
      return;
    }
    let cancelled = false;
    let inFlight = false;
    let lastRefresh = 0;
    const publish = (next: AuthorityResult, orderNext: AuthorityResult) => {
      if (cancelled) return;
      setAuthoritySnapshot((snapshot) => {
        const replacement = { exchange: authorityExchange, result: next, orderResult: orderNext };
        const orderPrev = snapshot.orderResult;
        const orderUnchanged = orderPrev.state === "available" && orderNext.state === "available"
          ? orderPrev.expiresMono === orderNext.expiresMono && orderPrev.authority.as_of === orderNext.authority.as_of
          : orderPrev.state === "unavailable" && orderNext.state === "unavailable" && orderPrev.reason === orderNext.reason;
        if (!orderUnchanged) return replacement;
        const prev = snapshot.result;
        if (snapshot.exchange !== authorityExchange || prev.state !== next.state) return replacement;
        if (prev.state === "unavailable" && next.state === "unavailable") {
          return prev.reason === next.reason ? snapshot : replacement;
        }
        if (prev.state === "available" && next.state === "available") {
          return prev.expiresMono === next.expiresMono &&
            prev.authority.authority_generation === next.authority.authority_generation &&
            prev.authority.as_of === next.authority.as_of &&
            prev.authority.active_session === next.authority.active_session &&
            prev.fromHandoff === next.fromHandoff
            ? snapshot
            : replacement;
        }
        return replacement;
      });
    };
    const refresh = async () => {
      if (cancelled || inFlight) return;
      inFlight = true;
      lastRefresh = performance.now();
      try {
        const next = await authorityLifetime.refresh(authorityExchange);
        publish(next, authorityLifetime.orderValue());
      } finally {
        inFlight = false;
      }
    };
    const tick = () => {
      // 미장 안내 판정은 분 단위([20:30, 21:00) ET)다. 초(秒)까지 갱신하면
      // DeskPage 전체가 매초 리렌더되므로, 분이 바뀔 때만 상태를 올린다.
      if (market === "us") {
        const minuteMs = Math.floor(Date.now() / 60_000) * 60_000;
        setClockMs((prev) => (prev === minuteMs ? prev : minuteMs));
      }
      const now = performance.now();
      const current = authorityLifetime.value();
      if (inFlight) {
        // The lifetime reports "loading" during refresh, while consumers still
        // hold the previous publication. Check its own expiry and the clock fence.
        const expired = { state: "unavailable", reason: "authority_expired" } as const;
        const clockAnomaly = !Number.isFinite(now) ||
          (current.state === "unavailable" && current.reason === "authority_expired_or_clock_anomaly");
        const expire = (result: AuthorityResult) =>
          result.state === "available" && (clockAnomaly || now >= result.expiresMono) ? expired : result;
        setAuthoritySnapshot((snapshot) => {
          if (snapshot.exchange !== authorityExchange) return snapshot;
          const result = advanceDisplay(snapshot.result, now, clockAnomaly);
          const orderResult = expire(snapshot.orderResult);
          return result === snapshot.result && orderResult === snapshot.orderResult
            ? snapshot
            : { exchange: authorityExchange, result, orderResult };
        });
        return;
      }
      const orderCurrent = authorityLifetime.orderValue();
      publish(current, orderCurrent);
      if (sessionAuthorityRefreshDue(current, now, lastRefresh, orderCurrent)) void refresh();
    };
    void refresh();
    const timer = window.setInterval(tick, 1_000);
    const onVisibility = () => {
      if (document.visibilityState !== "hidden") void refresh();
    };
    document.addEventListener("visibilitychange", onVisibility);
    return () => {
      cancelled = true;
      authorityLifetime.reset();
      window.clearInterval(timer);
      document.removeEventListener("visibilitychange", onVisibility);
    };
  }, [rules, market, authorityExchange, authorityLifetime]);

  const authority = authorityResult.state === "available"
    ? authorityResult.authority
    : undefined;
  // r2: UN-only fallback display. When the integrated authority is unknown, the
  // individually confirmed KRX/NXT verdicts may be shown beside "미확인". It is
  // display text only and is disabled (zero requests) whenever UN is confirmed.
  const krSupplementWanted = shouldQueryKrSupplement(market, authorityExchange, authority);
  const [krSupplementText, setKrSupplementText] = useState<string | null>(null);
  const [krSupplement] = useState(() => new KrAuthoritySupplement(setKrSupplementText));
  useEffect(() => {
    krSupplement.setEnabled(krSupplementWanted);
    if (!krSupplementWanted) return;
    krSupplement.tick();
    const timer = window.setInterval(() => krSupplement.tick(), 1_000);
    const onVisibility = () => {
      if (document.visibilityState !== "hidden") krSupplement.tick();
    };
    document.addEventListener("visibilitychange", onVisibility);
    return () => {
      window.clearInterval(timer);
      document.removeEventListener("visibilitychange", onVisibility);
      krSupplement.setEnabled(false);
    };
  }, [krSupplement, krSupplementWanted]);
  // US follows the server's active session. KR keeps the user-selected exchange
  // tab; the server authority only marks whether that selected axis is open.
  const liveSessionId = authority?.state === "open"
    ? market === "us"
      ? usAuthoritySessionId(authority.active_session)
      : krAuthoritySessionId(authorityExchange)
    : null;
  const session = market === "us" && rules.requiresSessionAuthority ? liveSessionId ?? "" : selectedSession;

  const prefillKey = `${market}:${selectedExchange ?? ""}:${selected}:${session}`;
  const [prefill, setPrefill] = useState<{ key: string; request: DeskPrefillRequest } | null>(null);
  const prefilledPrice = prefill?.key === prefillKey ? prefill.request : null;
  if (prefill && prefill.key !== prefillKey) setPrefill(null);
  const requestPrefill = useCallback((price: number) => {
    setPrefill({ key: prefillKey, request: { price } });
  }, [prefillKey]);

  // 상품군은 명시 선택값이 있으면 그것을, 없으면 종목코드 패턴으로 보수 추론한다.
  // 조회 전용이면 첫 프레임부터 탭을 `info` 로 두어 주문 폼·주식 탭 깜빡임을 막는다.
  const inferredProductType = selectedProductType ?? inferDeskProductType(presentation.id, selected);
  // 상품군 판정 전(명시·추론 없음 + 일치하는 product-info 응답 없음)에는 주문 패널을 첫 프레임부터
  // 「확인 중」으로 잠근다. 응답은 한 번 확정되면 늦은 기업정보 덮어쓰기에도 유지한다.
  const [confirmedInfo, setConfirmedInfo] = useState<DeskProductInfo | null>(null);
  const matchingConfirmedInfo = matchProductInfo(presentation.id, selected, confirmedInfo);
  const confirmedProductType = resolveConfirmedDeskProductType(presentation.id, selected, selectedProductType, matchingConfirmedInfo);
  const readOnlyProduct = isReadOnlyDeskProduct(confirmedProductType) || Boolean(matchingConfirmedInfo && matchingConfirmedInfo.orderSupported === false);
  const productPending = Boolean(selected) && !confirmedProductType && !readOnlyProduct;
  useEffect(() => {
    if (readOnlyProduct) setTab("info");
  }, [readOnlyProduct, selected]);

  const {
    overlay,
    status,
    live,
    selectIntradayHistoryDate,
    entry,
    reportEntryDisplay,
    checkOrders,
    reconcile,
    retryStockInfo,
    productProbeError,
    retryProductInfo,
    retryCandles,
  } = useDeskLiveData({
    market: presentation.id,
    code: selected,
    exchange: selectedExchange ?? undefined,
    session,
    timeframe,
    enabled: feedEnabled,
    tab,
    entryVisible,
    minuteIntentAt: minuteIntent.current,
    usAuthority: authority,
    readOnlyProduct,
    productPending,
    productType: inferredProductType,
  });

  const overlayProductInfo = matchProductInfo(presentation.id, selected, overlay.stockInfo?.productInfo);
  useEffect(() => {
    if (overlayProductInfo) setConfirmedInfo(overlayProductInfo);
  }, [overlayProductInfo]);
  // 주문 패널은 렌더 시점의 최신 응답을 바로 쓴다(상태 반영을 기다리는 한 프레임도 잠금 해제·전환 지연 없음).
  const orderProductInfo = overlayProductInfo ?? matchingConfirmedInfo;
  const orderConfirmedType = resolveConfirmedDeskProductType(presentation.id, selected, selectedProductType, orderProductInfo);
  const orderReadOnly = isReadOnlyDeskProduct(orderConfirmedType) || Boolean(orderProductInfo && orderProductInfo.orderSupported === false);
  const orderProductPending = Boolean(selected) && !orderConfirmedType && !orderReadOnly;
  // 잠금은 그대로 두고 판정 프로브 실패만 드러낸다. 다른 경로(fetchStockInfo 등)로 확정되면 즉시 null.
  const orderProductError = orderProductPending ? productProbeError : null;

  // `product_type` 없는 직접 URL(`/markets?code=57JBHH`)도 서버 판정(product-info)으로
  // 조회 전용 상품군을 발견하면 즉시 전환한다 — 주식 폴링·SSE·주문 폼을 멈춘다.
  // 현재 선택 종목과 일치하는 응답만 인정해 이전 종목 응답의 늦은 도착을 막는다.
  useEffect(() => {
    const discovered = resolveDiscoveredReadOnlyProductType(
      presentation.id,
      selected,
      overlay.stockInfo?.productInfo,
    );
    if (discovered && selectedProductType !== discovered) {
      setSelectedProductType(discovered);
    }
  }, [presentation.id, selected, overlay.stockInfo?.productInfo, selectedProductType]);

  const slot = useCallback(
    (domain: DeskLiveDomain): DeskSlotStatus & { realtimeState?: DeskRealtimeState } => {
      const slot = toSlotStatus(status[domain]);
      return domain === "orderbook" && live.bookState ? { ...slot, realtimeState: live.bookState } : slot;
    },
    [status, live.bookState],
  );
  const activeSession = presentation.sessions.find((item) => item.id === session);
  const officialPeriod = ["D", "W", "M", "Y"].includes(timeframe);
  const sessionSplitPending =
    !rules.requiresSessionAuthority &&
    feedEnabled &&
    !officialPeriod &&
    status.candles.origin === "live" &&
    overlay.candleAxis == null;

  const quoteStreamFresh = live.quoteStreamAlive;
  // 연결 배지 전용 — 3초 체결 신선도가 아니라 12초 파이프 생존(하트비트)이다.
  // 주문가·평가·차트·폴 게이트는 위 `quoteStreamFresh` 를 그대로 쓴다.
  const quoteStreamConnected = live.quotePipeAlive !== undefined ? live.quotePipeAlive : quoteStreamFresh;
  // 데이터 신선도 — 폴 재개·실패 상태에 사용하고 사다리는 원천 수신 시각으로 고른다.
  const bookStreamFresh = live.bookStreamAlive;
  // 파이프 생존과 호가 신선도는 별개다. 배지는 신선도/수신 멎음/단절을 구분한다.
  const bookPipeAlive = live.bookPipeAlive;
  const polledWatchlist = overlay.watchlist;
  const quoteBootstrapping = live.quoteBootstrapping === true;
  const displayAxis=rules.quoteAxisContext(session,authority).axis;
  const displayFallbackCandidate = overlay.displayFallbackPrice;
  const displayFallback = displayFallbackCandidate &&
    Number.isFinite(displayFallbackCandidate.price) && displayFallbackCandidate.price > 0 &&
    displayFallbackCandidate.code.trim().toUpperCase() === selected.trim().toUpperCase()
    ? displayFallbackCandidate : null;
  const fallbackQuote = useMemo<DeskLiveQuoteSnapshot | null>(() => displayFallback ? {
    kind: "snapshot", code: selected, price: displayFallback.price, change: null, changeRate: null,
    open: null, high: null, low: null, volume: null, strength: null, tradeTime: "", ts: 0,
    axis: displayAxis ?? (presentation.id === "us" ? "regular" : "UN"),
    tradingDate: null, source: "detail_fallback", priceDate: "", quotedAt: null,
    observedAt: null, staleReason: "detail_fallback", durableAt: null,
  } : null, [displayFallback, displayAxis, presentation.id, selected]);
  const displayQuotes=useMemo(()=>{
    const axis=rules.quoteAxisContext(session,authority).axis;
    return Object.fromEntries((polledWatchlist??[]).filter(item => !item.symbolUnconfirmed).map(item=>{
      const base=chooseDeskDisplayedQuote(live.displayByCode?.[item.code]??live.byCode[item.code],item,presentation.id,axis,adapter.intervals.candles??0,live.byCode[item.code],undefined,authority);
      const chart=item.code===selected?chartQuoteObservation(overlay,timeframe,item.code,axis,base,presentation.id):null;
      return [item.code,chooseDeskDisplayedQuote(base,undefined,presentation.id,axis,adapter.intervals.candles??0,chart,undefined,authority)];
    }));
  },[polledWatchlist,live.byCode,live.displayByCode,overlay.candles,overlay.officialCandles,overlay.candleAuthority,overlay.candleAxis,timeframe,selected,rules,session,authority,presentation.id,adapter.intervals.candles]);
  const listedSelectionUnconfirmed = polledWatchlist?.some(item => item.code === selected && item.symbolUnconfirmed);
  const closePending = live.pendingCloseCodes?.includes(selected);
  // 비구독 종목(폴 목록에 없는 선택 종목)도 차트에서 확인된 축의 일봉/분봉 관측을
  // 표시 전용으로 쓸 수 있다. 실시간 체결이 아니며 출처 라벨이 그 사실을 밝힌다.
  const selectedChartObservation = useMemo(() => {
    if (!selected || closePending || listedSelectionUnconfirmed) return null;
    return chartQuoteObservation(overlay, timeframe, selected, displayAxis, null, presentation.id);
  }, [selected, closePending, listedSelectionUnconfirmed, overlay, timeframe, displayAxis, presentation.id]);
  const selectedObservation = displayQuotes[selected] ?? live.displayByCode?.[selected] ?? live.selected ?? selectedChartObservation;
  const displayedSelected = !listedSelectionUnconfirmed && !closePending && selectedObservation &&
    quoteMatchesVenue(displayAxis, selectedObservation) ? selectedObservation : undefined;
  const watchlist = useMemo<DeskWatchlistInstrument[] | undefined>(() => {
    if (!polledWatchlist) return polledWatchlist;
    return polledWatchlist.map(row => {
      const item = { ...row, realtimeState: live.quoteStates?.[row.code] };
      const quote = displayQuotes[item.code];
      const quotePending = quoteBootstrapping && !quote;
      if (item.symbolUnconfirmed) return { ...item, price: null, rate: null, spark: undefined, quoteLabel: undefined, sparkLabel: undefined };
      if (live.pendingCloseCodes?.includes(item.code)) return { ...item, price: null, rate: null, quoteLabel: REGULAR_CLOSE_PENDING_LABEL };
      if (!feedEnabled) return { ...item, ...(quotePending ? { quotePending: true } : {}), quoteLabel: displayedQuoteSourceLabel(null, item, presentation.id, rules.quoteAxisContext(session, authority).axis) ?? undefined };
      const values = live.sparkByCode[item.code];
      const times = live.sparkTimesByCode[item.code];
      if (!quote && !values) return {...item, ...(quotePending ? { quotePending: true } : {}), quoteLabel: displayedQuoteSourceLabel(null, item, presentation.id, rules.quoteAxisContext(session, authority).axis) ?? undefined};
      const spark =
        values && times && times.length === values.length
          ? values.map((value, index) => ({ ts: times[index], v: value }))
          : values;
      const basis = live.sparkBasisByCode?.[item.code];
      const requestedScope = presentation.id === "us"
        ? authority?.active_session ?? ""
        : ({ J: "regular", NX: "nxt", UN: "integrated" } as Record<string, string>)[session] ?? session;
      const sourceName = ({ integrated: "통합", nxt: "NXT", regular: presentation.id === "kr" ? "KRX" : "정규장",
        premarket: "프리마켓", after: "애프터", daytime: "주간" } as Record<string, string>)[basis?.session ?? ""];
      const otherSession = basis?.session !== undefined && basis.session !== requestedScope;
      const basisLabel = basis && (basis.date !== quote?.priceDate || otherSession || basis.sourceNote)
        ? ["추이", otherSession ? `${sourceName ?? "세션 미구분"} 기록` : undefined, basis.date, basis.sourceNote].filter(Boolean).join(" · ")
        : undefined;
      return {
        ...item, ...(quotePending ? { quotePending: true } : {}), sparkLabel: basisLabel, quoteLabel: displayedQuoteSourceLabel(quote, item, presentation.id, rules.quoteAxisContext(session, authority).axis) ?? undefined,
        // 보조 관측(애프터 마지막 값)은 시장 분기 없이 공용 포맷터가 만든다.
        // 관측이 없거나 낡으면 포맷터가 `-` 로 끝나는 문구를 돌려준다.
        secondaryQuoteLabel: formatSecondaryQuoteLabel(quote?.secondaryObservation, presentation.id, presentation.price) ?? undefined,
        ...(quote ? { price: quote.price, rate: quote.changeRate } : {}),
        ...(spark ? { spark } : {}),
      };
    });
  }, [
    feedEnabled,
    polledWatchlist,
    live.quoteStates,
    live.pendingCloseCodes,
    quoteStreamFresh,
    live.byCode,
    displayQuotes,
    live.sparkByCode,
    live.sparkTimesByCode,
    live.sparkBasisByCode,
    live.quoteBootstrapping,
    quoteBootstrapping,
    rules, session, authority, presentation.id,
  ]);

  // 최초 선택만 성공 목록으로 채운다. 시세 누락·실제 빈 목록·오류가 기존
  // 선택/이름/원 거래소를 다른 첫 종목으로 바꾸어서는 안 된다(U7).
  const firstConfirmed = watchlist?.find(item => !item.symbolUnconfirmed);
  if (!selected && firstConfirmed) {
    setSelected(firstConfirmed.code);
    const exchange = firstConfirmed.exchange;
    setSelectedExchange(exchange === "NAS" || exchange === "NYS" || exchange === "AMS" ? exchange : null);
  }

  const selectCode = useCallback((code: string, selectedVenue?: string, productType?: DeskProductType) => {
    if (watchlist?.some(item => item.code === code && item.symbolUnconfirmed)) return;
    setSelected(code);
    setSelectedProductType(inferDeskProductType(presentation.id, code, productType));
    const exchange = selectedVenue ?? watchlist?.find((item) => item.code === code)?.exchange;
    setSelectedExchange(exchange === "NAS" || exchange === "NYS" || exchange === "AMS" ? exchange : null);
  }, [watchlist, presentation.id]);

  const livePortfolio = useMemo(
    () =>
      revalueDeskPortfolio({
        market: presentation.id,
        session,
        account: overlay.account,
        holdings: overlay.holdings,
        myPosition: overlay.myPosition,
        selectedCode: selected,
        quotes: live.byCode,
        streamAlive: feedEnabled && quoteStreamFresh &&
          (market !== "us" || !rules.requiresSessionAuthority || authority?.state === "open"),
      }),
    [
      presentation.id,
      rules,
      session,
      overlay.account,
      overlay.holdings,
      overlay.myPosition,
      selected,
      live.byCode,
      feedEnabled,
      quoteStreamFresh,
      authority,
    ],
  );

  const summaryQuote = displayedSelected ?? fallbackQuote;
  const closedSummary = authority?.state === "closed" && !(quoteBootstrapping && !summaryQuote);
  const merged = useMemo(
    () => ({
      ...deskSummary(overlay, timeframe, presentation.price, rules.fmt.qty,
        summaryQuote, closedSummary, presentation.id),
      intraday: intradayQuoteBasis(overlay.intraday, live.selected),
      technical: overlay.technical,
      flow: overlay.flow,
      peers: overlay.peers,
      news: overlay.news,
      community: overlay.community,
      financials5y: overlay.financials5y,
      financials: asFullFinancials(overlay.financials),
      agentReports: overlay.agentReports,
      account: livePortfolio.account,
      holdings: livePortfolio.holdings,
      myPosition: livePortfolio.myPosition,
      orders: overlay.orders,
      orderMeta: overlay.orderMeta,
      stockInfo: overlay.stockInfo,
    }),
    [overlay, livePortfolio, presentation.id, live.selected, summaryQuote, closedSummary, timeframe],
  );

  const matched = watchlist?.find((item) => item.code === selected && (!selectedExchange || item.exchange === selectedExchange));
  useEffect(() => {
    const exchange = matched?.exchange;
    if (exchange === "NAS" || exchange === "NYS" || exchange === "AMS") setSelectedExchange(exchange);
  }, [matched?.exchange]);
  const polledMatched = polledWatchlist?.find((item) => item.code === selected && (!selectedExchange || item.exchange === selectedExchange));
  const [selectionMeta, setSelectionMeta] = useState<typeof matched>(undefined);
  if (matched && matched !== selectionMeta) setSelectionMeta(matched);
  const active = matched ?? (selectionMeta?.code === selected && (!selectedExchange || selectionMeta.exchange === selectedExchange) ? { ...selectionMeta, price: null, rate: null } : selected ? { code: selected, name: outsideNames.get(selected) ?? overlay.stockInfo?.productInfo?.name ?? selected, exchange: selectedExchange ?? undefined, price: null, rate: null } : undefined);
  const selectedQuote = live.selected;
  // ls-detail (displayFallbackQuote) is a header/KPI display fallback only. It is
  // never inserted into live.byCode and never becomes the order event price.
  const livePrice = closePending ? null : displayedSelected?.price ?? displayFallback?.price ?? matched?.price ?? null;
  const liveRate = closePending ? null : displayedSelected
    ? displayedSelected.changeRate
    : displayFallback ? null : matched?.rate ?? null;
  // 정식 조회 실패 문구는 선택 종목이 지금 표시하는 값의 종류로 뒷부분을 정한다.
  const quoteNotice = quoteLookupNotice(live.quoteLookupError, displayedSelected);
  const livePriceLabel = closePending ? REGULAR_CLOSE_PENDING_LABEL : quoteLabelWithLookupError(
    displayFallback && !displayedSelected
      ? "종목 상세 기준 · 표시 전용"
      : displayedQuoteSourceLabel(displayedSelected, matched, presentation.id, rules.quoteAxisContext(session, authority).axis),
    quoteNotice,
  );
  // REST 부트스트랩은 표시만 한다. 주문·차트 입력은 종전 폴 값 또는 실제 SSE
  // 프레임(ts>0)만 받으며 공식 종가/복원 snapshot을 체결로 소비하지 않는다.
  // Keep the candidate's chart display input separate from strict order input.
  // The confirmation lifetime gates US price only. KR price/display keeps its
  // pre-E2 behavior; KR order permission stays with OrderAuthority/capability.
  const priceAuthorityGate = sessionAuthorityGatesPrice(market, rules.requiresSessionAuthority);
  const displayAuthorityCurrent = !priceAuthorityGate ||
    (authorityResult.state === "available" && performance.now() < authorityResult.expiresMono);
  const currentStreamQuote = selectedQuote?.ts && quoteStreamFresh &&
    (!priceAuthorityGate || usQuoteSampleCurrent(selectedQuote, session, authority));
  const currentPollQuote = !priceAuthorityGate || Boolean(polledMatched?.quoteFrame &&
    usCurrentQuoteAxis(polledMatched.quoteFrame, session, authority));
  const symbolUnconfirmed = listedSelectionUnconfirmed || active?.symbolUnconfirmed === true;
  const displayEventPrice = symbolUnconfirmed || !displayAuthorityCurrent ? null : currentStreamQuote
    ? selectedQuote!.price
    : currentPollQuote && !polledMatched?.quoteDisplayOnly ? polledMatched?.price ?? null : null;
  const eventPrice = deskOrderEventPrice({
    market,
    requiresSessionAuthority: rules.requiresSessionAuthority,
    orderAuthority: authoritySnapshot.exchange === authorityExchange ? authoritySnapshot.orderResult
      : { state: "unavailable", reason: "selected_exchange_changed" },
    displayAuthority: authority, nowMono: performance.now(), session, selectedQuote, quoteStreamFresh,
    polledQuote: polledMatched,
  });
  const listState = overlay.watchlistStatus;
  const listSlot: DeskSlotStatus = listState
    ? { phase: listState.state === "error" || listState.state === "stale" ? "failed" : "live", reason: listState.reason }
    : slot("quote");
  const orderController: DeskOrderController = useDeskOrderController({
    market: presentation.id,
    code: selected,
    name: active?.name ?? selected,
    symbolUnconfirmed,
    session,
    exchange: presentation.id === "us" ? active?.orderExchange : active?.exchange,
    lastPrice: symbolUnconfirmed ? null : eventPrice,
    prefilledPrice: symbolUnconfirmed ? null : prefilledPrice,
    account: merged.account,
    position: merged.myPosition,
    enabled: feedEnabled,
    keyboardShortcuts,
    orderUnsupported: orderReadOnly,
    orderProductPending,
    orderProductError,
    onRetryProductCheck: retryProductInfo,
    onRefresh: handleBrokerChange,
    onCheckOrders: checkOrders,
    reconcile,
  });

  const quoteSlot = useMemo(
    () => composeDeskQuoteSlot({
      closePending,
      quoteBootstrapping,
      livePrice,
      base: slot("quote"),
      quoteNotice,
      sparkNote: live.sparkNote,
    }),
    [slot, closePending, quoteNotice, live.sparkNote, quoteBootstrapping, livePrice],
  );

  // Fresh live orderbook/tape gating stays US-only; KR keeps its existing
  // received-row/partial-receipt behavior when authority is temporarily down.
  const usCurrent = market === "us"
    ? (!rules.requiresSessionAuthority || authority?.state === "open")
    : true;
  const freshBook = usCurrent && bookStreamFresh ? live.book : null;
  const [bookEvidence, setBookEvidence] = useState<OrderbookEvidence | null>(null);
  const { asks: liveAsks, bids: liveBids, meta: liveBookMeta, evidence: nextBookEvidence } = mergeDeskOrderbook(live.book, overlay, {
        connected: bookStreamFresh,
        pipeAlive: bookPipeAlive, hasFrame: live.bookFrameSeen,
        scopeKey: orderbookScope(presentation.id,session,selected),
        disconnectNote: live.bookPipeNote,
        // 국장 호가 연결은 market=으로 선택 축의 잔량만 받는다(시세 축과 별개).
        axis: presentation.id === "kr" && (session === "J" || session === "NX" || session === "UN")
          ? session : undefined,
      }, bookEvidence);
  useEffect(() => { if (nextBookEvidence !== bookEvidence) setBookEvidence(nextBookEvidence); }, [nextBookEvidence, bookEvidence]);

  const initialBook = !liveBookMeta && live.bookSnapshot?.scopeKey === orderbookScope(presentation.id, session, selected)
    ? live.bookSnapshot : undefined;
  const askLevels = liveAsks ?? initialBook?.asks;
  const bidLevels = liveBids ?? initialBook?.bids;
  const baseOrderbookMeta: DeskOrderbookMeta | undefined = liveBookMeta ?? (initialBook ? {
    origin: "live", connected: false, displayOnly: true, orderEntryOnly: false,
    syncedAt: initialBook.quotedLabel ?? "호가 시각 없음", source: "feed_snapshot",
    tradeStrength: null, tradeStrengthStatus: "idle", orderbookStrength: null,
    expectedPrice: null, expectedVolume: null, spread: ladderSpread(initialBook.asks, initialBook.bids),
  } : undefined);

  const auctionMeta = presentation.id === "kr" ? auctionPresentation(overlay.auction, selected, session) : null;
  // 예상체결은 호가와 독립적으로 도착한다. 호가 원천이 없을 때 메타를
  // 합성하면 실패한 REST 폴이 성공 배지로 보이므로 실제 호가 메타에만 덧씌운다.
  const orderbookMeta: DeskOrderbookMeta | undefined = baseOrderbookMeta && auctionMeta
    ? { ...baseOrderbookMeta, ...auctionMeta } : baseOrderbookMeta;
  const retainedBookAfterFailure = Boolean(baseOrderbookMeta &&
    !freshBook && slot("orderbook").phase === "failed");

  // 초기 목록·실시간 체결은 선택한 종목·세션 문맥에 묶인 기록이라 닫힌 장에서도 그 시각 그대로 보인다.
  const tape = live.tape ?? (usCurrent ? overlay.tape : undefined);
  const tapeNote = live.tapeNote;
  const domains = Object.keys(status) as DeskLiveDomain[];
  const liveDomains = domains.filter((domain) => status[domain].origin === "live");
  const lastSync = liveDomains
    .map((domain) => status[domain].syncedAt)
    .filter((value): value is string => Boolean(value))
    .sort()
    .at(-1);
  const statusTitle = useMemo(
    () =>
      (Object.keys(status) as DeskLiveDomain[])
        .map((domain) => {
          const domainSlot = toSlotStatus(status[domain]);
          const label = DESK_LIVE_DOMAIN_LABELS[domain];
          const mark =
            domainSlot.phase === "live"
              ? "○"
              : domainSlot.phase === "failed"
                ? "✕"
                : ["unsupported", "idle", "empty"].includes(domainSlot.phase)
                  ? "—"
                  : "…";
          const what = domainSlot.phase === "idle" ? "미조회" : domainSlot.phase === "empty" ? "자료 없음" :
            domainSlot.phase === "live"
              ? "라이브"
              : domainSlot.phase === "failed"
                ? "조회 실패"
                : domainSlot.phase === "unsupported"
                  ? "미제공"
                  : "불러오는 중";
          return `${mark} ${label} — ${what}${domainSlot.reason ? ` (${domainSlot.reason})` : ""}`;
        })
        .join("\n"),
    [status],
  );

  return {
    presentation,
    selected,
    setSelected: selectCode,
    selectedExchange,
    selectedProductType: inferredProductType,
    readOnlyProduct,
    tab,
    setTab,
    timeframe,
    setTimeframe,
    session,
    setSession,
    feedEnabled,
    setFeedEnabled,
    filterVisible,
    setFilterVisible,
    filter,
    setFilter,
    prefilledPrice,
    requestPrefill,
    handleBrokerChange,
    authorityResult,
    authority,
    krSupplementText,
    liveSessionId,
    clockMs,
    activeSession,
    sessionSplitPending,
    overlay,
    status,
    live,
    selectIntradayHistoryDate,
    slot,
    retryStockInfo,
    retryCandles,
    retryAvailable: (["candles", "intraday", "technical", "stockInfo", "news", "community", "account"] as const)
      .some(domain => slot(domain).phase === "failed"),
    watchlist,
    merged,
    candles: overlay.candles,
    officialCandles: overlay.officialCandles,
    indicators: overlay.indicators,
    rsSeries: overlay.rsSeries,
    active,
    livePrice,
    liveRate,
    livePriceLabel,
    displayFallbackPrice: displayFallback,
    entry,
    reportEntryDisplay,
    setEntryVisible,
    // Measurement only: describe the value actually adopted by the header.
    priceEvidence: selectedQuote ? {
      code: selectedQuote.code, axis: selectedQuote.axis, source: selectedQuote.source,
      value: selectedQuote.price, observedAt: selectedQuote.observedAt, receivedAt: selectedQuote.ts,
    } : displayFallback && livePrice === displayFallback.price ? {
      code: selected, axis: displayAxis, source: "detail_fallback", value: displayFallback.price,
    } : { code: matched?.code ?? null,
      axis: entry.quote === "display" && livePrice === entry.quoteValue ? session : null,
      source: entry.quote === "display" && livePrice === entry.quoteValue ? "quote" : "watchlist", value: livePrice },
    eventPrice,
    displayEventPrice,
    orderController,
    quoteSlot,
    listSlot,
    quoteStreamFresh,
    quoteStreamConnected,
    askLevels,
    bidLevels,
    orderbookMeta,
    auctionMeta,
    retainedBookAfterFailure,
    tape,
    tapeNote,
    domains,
    liveDomains,
    lastSync,
    statusTitle,
  };
}

export type DeskController = ReturnType<typeof useDeskController>;
