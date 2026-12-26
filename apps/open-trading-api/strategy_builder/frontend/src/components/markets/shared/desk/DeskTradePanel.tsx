"use client";

/**
 * 신 데스크 주문 controller + ds-* 주문 티켓.
 *
 * 구 `DomesticTradePanelCard`와 `OverseasStocksPage`의 주문 로직을 한 controller로
 * 이식했다. 폼·매수가능 조회·실전 보호·제출·정정·취소 상태가 한 reducer에 있어
 * 주문 기능을 작은 훅 여러 개로 파편화하지 않는다. 표현은 이 파일 아래 티켓과
 * `DeskOrderActivityPanel`이 같은 controller를 나눠 쓴다.
 */

import { WATCHLIST_SYMBOL_UNCONFIRMED } from "@/lib/watchlist-normalize";
import { normalizeDomesticOrderCode, normalizeDomesticStockCode } from "@/lib/domestic-stock-code";
import {
  useCallback,
  useDeferredValue,
  useEffect,
  useMemo,
  useReducer,
  useRef,
  useSyncExternalStore,
} from "react";
import { useLiveOrders } from "@/hooks/useLiveOrders";
import { useAuth, useExecutionBroker } from "@/hooks";
import { useFocusTrap } from "@/generated/frontend-shared/hooks/use-focus-trap";
import {
  cancelOrder,
  clearAccountCache,
  executeOrder,
  getOrderBuyable,
  modifyOrder,
  type MutationRequestOptions,
} from "@/lib/api/orders";
import {
  getOverseasBrokerCapabilities,
  getOverseasHolidayCalendar,
  getOverseasSearchInfo,
  type OverseasBrokerCapabilities,
  type OverseasBrokerSessionPolicy,
} from "@/lib/api/overseas-market";
import { ApiError, normalizeApiErrorPayload, screenErrorMessage, screenText } from "@/lib/api/client";
import { isWebSessionUnsentAbort } from "@/lib/api/web-session";
import type { DeskOrderCheckResult } from "./live/types";
import { formatMutationErrorMessage } from "@/lib/api/mutation-error";
import {
  describeUsOrderCapabilities,
  type OrderRoute,
} from "@/components/markets/shared/overseas-market-utils";
import { usSessionAt } from "@/components/markets/shared/us-session";
import { usBlueOceanQuoteNotice } from "@/components/markets/shared/us-blueocean-notice";
import {
  normalizeOverseasExchangeCode,
  orderExchangeForOverseasMarket,
  productTypeForOverseasMarket,
} from "@/lib/overseas-stocks";
import type { ExecutionBrokerProvider } from "@/types/execution";
import type { OrderRequest } from "@/types/order";
import type {
  DeskAccount,
  DeskMyPosition,
  DeskOrder,
  MarketId,
  MarketPresentation,
} from "./types";

import { getOrderCapability, previewOrder, type OrderCapability, type OrderResolution, type OrderResolutionRequest } from "@/lib/api/order-resolution";
import { canSkipOrderConfirmation, rememberOrderConfirmation, resetOrderConfirmation, orderConfirmationRevision } from "@/lib/order-confirmation";
import { DsConfirmSheet } from "@/components/ui/DsConfirmSheet";
import { DeskOrderNumberInput, normalizeOrderInput, parseOrderPrice } from "./DeskOrderNumberInput";

import { MODIFY_PARTIAL_FILL_MESSAGE, cancelBlockReason, deskOrderRowKey, isOrderProvenUnfilled, modifyQuantityBlockReason, orderAmendCancelContract } from "./orderQtyContract";
import { ORDER_RESULT_LOCK_MESSAGE, orderResultLockKey, readOrderResultLock, subscribeOrderResultLock, lockOrderResult, clearOrderResultLock } from "./order-result-lock";
import {
  reconcileBlocksSend,
  reconcileHalt,
  reconcileNotices,
  reconcileQueryNote,
  reconcileSymbolLock,
  type DeskReconcileView,
} from "./order-reconcile-view";
import { DeskReconcileNotices } from "./order-reconcile-ui";

type Side = "BUY" | "SELL";
type PriceType = "limit" | "market";
type LsVenue = "KRX" | "NXT" | "";
type Confirmation = { title: string; name: string; code: string; side: Side; quantity: number; price: number; amount: number; resolution: OrderResolution; allowSkip: boolean };
type Buyable = { amount: number | null; quantity: number | null; estimated?: boolean; staleReason?: string };

type OrderState = {
  /** 시장·종목·거래소·세션의 완전한 문맥. 이 값이 다르면 저장 상태는 다른 주문 대상의 것이다. */
  instrumentKey: string;
  orderCapabilityKey?: string;
  orderCapability: OrderCapability | null;
  panelVenue: { fingerprint: string; venue: string | null; reason?: string } | null;
  venueManual: boolean;
  venueInvalid: boolean;
  confirmation: Confirmation | null;
  skipConfirmation: boolean;
  side: Side;
  priceType: PriceType;
  quantity: string;
  price: string;
  dryRun: boolean;
  confirmLive: boolean;
  lsVenue: LsVenue;
  submitting: boolean;
  actionBusy: string | null;
  message: string | null;
  error: string | null;
  buyable: Buyable | null;
  buyableKey?: string;
  /** Last successful display value. Price-specific validation still uses buyableKey. */
  buyableDisplay?: { key: string; value: Buyable };
  buyableLoading: boolean;
  buyableError: string | null;
  /** Read warnings belong to the display context, not the changing price key. */
  buyableErrorKey?: string;
  buyableRetry: number;
  referenceRetry: number;
  quantityTouched: boolean;
  orderInputTouched: boolean;
  clockMs: number;
  usReference: {
    key: string;
    daytimeSupported: boolean | null;
    holiday: boolean | null;
    note: string | null;
  } | null;
  usCapability: {
    key: string;
    value: OverseasBrokerCapabilities | null;
    error: string | null;
  } | null;
};

const INITIAL_STATE: OrderState = {
  instrumentKey: "",
  orderCapability: null, panelVenue: null, venueManual: false, venueInvalid: false, confirmation: null, skipConfirmation: false,
  side: "BUY",
  priceType: "limit",
  quantity: "1",
  price: "",
  dryRun: false,
  confirmLive: false,
  lsVenue: "",
  submitting: false,
  actionBusy: null,
  message: null,
  error: null,
  buyable: null,
  buyableLoading: false,
  buyableError: null,
  buyableRetry: 0,
  referenceRetry: 0,
  quantityTouched: false,
  orderInputTouched: false,
  clockMs: 0,
  usReference: null,
  usCapability: null,
};

type OrderAction =
  | { type: "patch"; patch: Partial<OrderState> }
  | { type: "instrument"; instrumentKey: string };

/** 시장·정규화 종목코드·거래소·세션을 모두 포함한다. 세션만 바뀌어도 다른 주문 대상이다. */
export function orderInstrumentKey(market: MarketId, code: string, exchange: string | undefined, session: string): string {
  return JSON.stringify([market, code, exchange ?? "", session]);
}

/**
 * 종목·거래소·세션 전환 시 주문 입력 상태를 새 대상의 빈 상태로 만든다.
 * `price` 는 절대 이전 대상에서 복사하지 않는다 — 이전 종목·세션 가격으로
 * 매수 가능 조회·미리보기·확인·제출이 나가면 안 된다. 사용자 환경 설정만 유지한다.
 */
export function resetOrderStateForInstrument(prev: OrderState, instrumentKey: string): OrderState {
  return {
    ...INITIAL_STATE,
    instrumentKey,
    dryRun: prev.dryRun,
    confirmLive: prev.confirmLive,
    lsVenue: prev.lsVenue,
    venueManual: prev.venueManual,
    venueInvalid: prev.venueInvalid,
    clockMs: prev.clockMs,
  };
}

function reducer(state: OrderState, action: OrderAction): OrderState {
  if (action.type === "instrument") {
    return resetOrderStateForInstrument(state, action.instrumentKey);
  }
  return { ...state, ...action.patch };
}

/**
 * 렌더 동기 게이트 — 저장 상태가 현재 주문 대상의 것이 아니면 effect 정리를
 * 기다리지 않고 이번 렌더부터 새 대상의 빈 상태를 쓴다. capability도 같은
 * 방식으로 현재 키가 아니면 렌더에서 제외한다.
 */
export function scopedOrderState(storedState: OrderState, instrumentKey: string, orderCapabilityKey: string): OrderState {
  const scoped = storedState.instrumentKey === instrumentKey
    ? storedState
    : resetOrderStateForInstrument(storedState, instrumentKey);
  return {
    ...scoped,
    orderCapability: scoped.orderCapabilityKey === orderCapabilityKey ? scoped.orderCapability : null,
  };
}

// 주문 결과·조치 안내는 조회 오류 문구로 치환하지 않는다.
export function orderResultIndeterminate(reason: string | null): boolean {
  return reason === ORDER_RESULT_LOCK_MESSAGE || !!reason && /(?:오류 코드:\s*result_indeterminate(?:\s|$)|^주문 결과 미확정)/.test(reason);
}

// A transport failure after sending cannot tell us whether the broker accepted it.
function orderMutationError(value: unknown): string {
  if (isWebSessionUnsentAbort(value)) return "세션이 종료되어 요청을 보내지 않았습니다. 다시 로그인해 주세요.";
  const payload = value instanceof ApiError ? value.payload : value instanceof Error ? undefined : normalizeApiErrorPayload(value);
  const code = payload?.error_code;
  const rejected = code && ["upstream_rejected", "invalid_request", "confirmation_required", "upstream_not_configured",
    "config_missing", "missing_credentials", "auth_failed", "unauthorized", "forbidden", "upstream_rate_limited"].includes(code);
  const notSent = payload?.sent === false;
  if (!rejected && !notSent) return ORDER_RESULT_LOCK_MESSAGE;
  return formatMutationErrorMessage(value, "주문 요청을 확인해 주세요.");
}

export function orderUserReason(reason: string, beforeSubmission = false): string {
  if (orderResultIndeterminate(reason) || reason === ORDER_RESULT_LOCK_MESSAGE) return ORDER_RESULT_LOCK_MESSAGE;
  const code = reason.match(/오류 코드:\s*(\S+)/)?.[1]
    ?? reason.match(/\b[a-z][a-z0-9]*(?:_[a-z0-9]+)+\b/i)?.[0] ?? reason.trim();
  const blocked: Record<string, string> = {
    venue_unavailable_for_symbol: "이 종목은 선택한 거래소에서 주문할 수 없습니다.",
    session_unavailable: "현재 거래 시간에는 주문할 수 없습니다.",
    order_session_unavailable: "현재 거래 시간에는 주문할 수 없습니다.",
    order_session_ended: "거래 시간이 종료되어 주문을 전송하지 않았습니다.",
    n18_policy_unavailable: "지금은 주문할 수 없습니다. 잠시 후 다시 시도해 주세요.",
    upstream_rejected: "주문이 거절되었습니다 · 주문 조건과 계좌 상태를 확인해 주세요.",
  };
  const fallback = beforeSubmission ? "주문 조건을 확인해 주세요."
    : "주문을 처리하지 못했습니다 · 주문 조건과 계좌 상태를 확인해 주세요.";
  if (blocked[code] && reason.split("\n")[0].includes(code)) return blocked[code];
  // A Korean prefix does not make an internal reason code user-facing.
  if (/\b[a-z][a-z0-9]*(?:_[a-z0-9]+)+\b|\bCOREEXP\b/i.test(reason.split("\n")[0])) return fallback;
  // The first line is the envelope's user message; hints/diagnostics are not reasons.
  const cleanReason = (line: string) => line.replace(/^(?:안내|order):\s*/i, "").replace(/\s*\([A-Z0-9][A-Z0-9_=-]*(?:,\s*[A-Za-z_]+=[A-Za-z0-9_-]+)*\)\s*$/i, "").replace(/\s*\(세션:\s*([^)]*)\)\s*$/, " · $1").trim();
  const userMessage = cleanReason(reason.split("\n")[0].trim());
  if (!/재시도 가능: 예/.test(reason) && /[가-힣]/.test(userMessage) &&
      !/upstream|core-engine|broker bridge|Rust|UI 확인|확인 헤더|HTTP/i.test(userMessage)) {
    const brokerCode = code === "upstream_rejected"
      ? reason.split("\n").find(line => line.startsWith("증권사 코드: ")) : undefined;
    return brokerCode ? `${userMessage}\n${brokerCode}` : userMessage;
  }
  if (blocked[code]) return blocked[code];
  if (!beforeSubmission && /재시도 가능: 예/.test(reason)) return "주문 연결에 실패했습니다 · 잠시 후 다시 시도해 주세요.";
  const line = reason.split("\n").map(line => line.trim()).find(line =>
    /[가-힣]/.test(line) && !/^(오류 코드|추적 ID|재시도 가능|Upstream HTTP)\s*:/i.test(line) &&
    !/upstream|core-engine|broker bridge|Rust|UI 확인|확인 헤더|HTTP|\b[45]\d\d\b|\b[a-z][a-z0-9]*(?:_[a-z0-9]+)+\b|\bCOREEXP\b/i.test(line));
  return (line ? cleanReason(line).replace(/\bLS\b(?!증권)/g, "LS증권").replace(/\bKIS\b/g, "한국투자증권") : undefined) ??
    fallback;
}


/** 주문유형 검증보다 휴장·차단 사유를 먼저 평가한다. 주문 차단 자체는 그대로 유지한다. */
export function orderSubmissionTypeReason(input: {
  market: MarketId;
  priceType: PriceType;
  supportedOrderTypes: readonly string[];
  disabledReason: string | null;
  blockReason?: string | null;
  venueTypeInvalid?: boolean;
}): string | null {
  if (input.disabledReason) return input.disabledReason;
  if (input.supportedOrderTypes.length === 0) {
    return input.blockReason
      ? orderUserReason(input.blockReason, true)
      : "현재 주문 가능한 시간이 아닙니다";
  }
  if (input.blockReason) return input.blockReason;
  if (!input.supportedOrderTypes.includes(input.priceType)) {
    return "현재 주문유형을 사용할 수 없습니다. 다시 선택해 주세요";
  }
  if (input.venueTypeInvalid) return "선택 거래소에서 현재 주문유형을 사용할 수 없습니다";
  return null;
}

function roundKrPrice(value: number) {
  return Math.round(value);
}

function initialPrice(market: MarketId, value: number | null | undefined) {
  if (!(value && value > 0)) return "";
  return market === "kr" ? String(roundKrPrice(value)) : value.toFixed(2);
}

export function domesticVenueFor(
  routingMode: OrderCapability["routing_mode"] | undefined,
  session: string,
  lsVenue: LsVenue,
): OrderRequest["venue"] {
  // 토스 공식 주문 계약에는 주문 단위 거래소 필드가 없다. 어느 탭에서도 보내지
  // 않고 계좌의 자동 최선집행 설정에 맡긴다.
  if (!routingMode || routingMode === "account_level") return undefined;
  if (routingMode === "explicit_exchange") return lsVenue || undefined;
  if (session === "J") return "KRX";
  if (session === "NX") return "NXT";
  return "SOR";
}

export function overseasOrderExchangeForRoute(
  exchange: string | undefined,
  route: OrderRoute,
): string {
  void route;
  // BAQ/BAY/BAA는 주간 시세·조회용이다. KIS 공식 daytime-order와
  // daytime-order-rvsecncl 본문은 일반 주문과 같은 NASD/NYSE/AMEX를 받는다.
  // 거래소를 알 수 없으면 빈 값 — 주문은 "거래소 확인 필요"로 이미 막혀 있고, 빈 값은 서버가 거절한다.
  const known = normalizeOverseasExchangeCode(exchange);
  return known ? orderExchangeForOverseasMarket(known) : "";
}

export function usRouteAt(
  clockMs: number,
  reference: OrderState["usReference"],
  referenceRequired: boolean,
  provider: string,
): { route: OrderRoute | null; label: string } {
  if (clockMs <= 0) return { route: null, label: "미장 주문 세션 판정 중" };
  const now = new Date(clockMs);
  const session = usSessionAt(now);
  const tradingDay = new Date(`${session.tradingDate}T00:00:00Z`).getUTCDay();
  if (tradingDay === 0 || tradingDay === 6) {
    return { route: null, label: "미국 거래일 기준 주말 휴장" };
  }
  if (referenceRequired && (!reference || reference.holiday === null)) {
    return { route: null, label: reference ? "장 달력 확인 실패" : "장 달력 확인 중" };
  }
  if (reference?.holiday) {
    return { route: null, label: "미국 시장 휴장" };
  }
  const capabilities = describeUsOrderCapabilities(now, "prod", provider);
  if (capabilities.daytime) {
    if (reference?.daytimeSupported === false) {
      return { route: null, label: "이 종목은 한국투자증권 주간거래 미지원" };
    }
    if (referenceRequired && reference?.daytimeSupported === null && reference.note) {
      return { route: null, label: "주간거래 지원 여부 확인 실패" };
    }
    return { route: "daytime-order", label: "미국 주간주문" };
  }
  if (capabilities.general) {
    return { route: "order", label: "해외주식 일반주문" };
  }
  if (capabilities.reservation) {
    return { route: "order-resv", label: "미국 예약주문" };
  }
  return { route: null, label: capabilities.note };
}

export type DeskOrderController = {
  accountPending: boolean;
  quantityPending: boolean;
  state: OrderState;
  market: MarketId;
  /** 정규화된 현재 종목코드 — 안내 배지가 종목을 판정할 때 쓴다. */
  code: string;
  session: string;
  provider: ExecutionBrokerProvider;
  providerLabel: string;
  brokerCapabilities: OrderCapability["broker_capabilities"];
  supportedOrderTypes: ("limit" | "market")[];
  route: OrderRoute | null;
  routeLabel: string;
  sessionPolicy: OverseasBrokerSessionPolicy | null;
  selectSuggestedProvider: (() => void) | null;
  venue: OrderRequest["venue"];
  brokerReady: boolean;
  disabledReason: string | null;
  symbolUnconfirmed?: boolean;
  /** 조회 전용 상품군 — 신규 주문 입력 UI 대신 잠금 카드를 그린다. */
  orderUnsupported?: boolean;
  /** 상품군 판정 전 — 판정이 끝날 때까지 주문 입력·사전점검·제출을 전면 잠근다. */
  orderProductPending?: boolean;
  /** 상품군 판정 조회가 실패했을 때의 오류 문구. 잠금은 유지하고 실패만 드러낸다. */
  orderProductError?: string | null;
  /** 상품군 판정을 다시 확인한다. */
  onRetryProductCheck?: () => void;
  /** 현재 티켓 입력까지 포함한 제출 차단 사유. 정정·취소에는 적용하지 않는다. */
  submitDisabledReason: string | null;
  /** Display only: background read failures never dismiss the consent prompt. */
  liveConsentRequired?: boolean;
  maxQuantity: number;
  /** Whether BUY quantity lookup can run for the current input. */
  buyableEligible?: boolean;
  /** Display only; never used by submit or ratio shortcuts. */
  displayBuyable?: Buyable | null;
  effectivePrice: number;
  estimatedAmount: number;
  keyboardShortcutsEnabled: boolean;
  transmissionVenue: string;
  setSide: (side: Side) => void;
  retryBuyable: () => void;
  retryReference: () => void;
  setPriceType: (priceType: PriceType) => void;
  setQuantity: (value: string) => void;
  setPrice: (value: string) => void;
  setDryRun: (value: boolean) => void;
  setConfirmLive: (value: boolean) => void;
  setLsVenue: (value: LsVenue) => void;
  applyRatio: (ratio: number) => void;
  confirmOrder: (accepted: boolean) => void;
  setSkipConfirmation: (skip: boolean) => void;
  resultLocked: boolean;
  checkingOrders: boolean;
  checkOrders: () => Promise<void>;
  /** D1·D2 서버 대사 상태 — 잠금 배너·주문 차단의 표시 원천. */
  reconcile?: DeskReconcileView;
  resultUnlockPending: boolean;
  confirmResultUnlock: (accepted: boolean) => void;
  submit: () => Promise<void>;
  cancel: (order: DeskOrder) => Promise<void>;
  modify: (order: DeskOrder, quantity: number, price: number) => Promise<void>;
};

export type DeskPrefillRequest = { price: number };

export function useDeskOrderController({
  market,
  code: selectedCode,
  name,
  symbolUnconfirmed = false,
  session,
  exchange,
  lastPrice,
  prefilledPrice,
  account,
  position,
  enabled,
  keyboardShortcuts = true,
  orderUnsupported = false,
  orderProductPending = false,
  orderProductError = null,
  onRetryProductCheck,
  onRefresh,
  onCheckOrders,
  reconcile,
}: {
  market: MarketId;
  code: string;
  name: string;
  symbolUnconfirmed?: boolean;
  session: string;
  exchange?: string;
  lastPrice?: number | null;
  prefilledPrice?: DeskPrefillRequest | null;
  account?: DeskAccount;
  position?: DeskMyPosition | null;
  enabled: boolean;
  /** 모바일은 입력 UI가 단축키를 등가 대체하므로 전역 B/S/비중 키를 등록하지 않는다. */
  keyboardShortcuts?: boolean;
  /** 조회 전용 상품 — 신규 주문·사전점검·매수가능·단축키를 전면 차단한다. */
  orderUnsupported?: boolean;
  /** 상품군 판정 전 — 사전점검·매수가능·preview·단축키·제출을 전면 차단한다. */
  orderProductPending?: boolean;
  orderProductError?: string | null;
  onRetryProductCheck?: () => void;
  onRefresh: () => void;
  onCheckOrders?: () => Promise<DeskOrderCheckResult>;
  reconcile?: DeskReconcileView;
}): DeskOrderController {
  const code = market === "kr" ? normalizeDomesticStockCode(selectedCode) : selectedCode;
  // 조회 전용 상품은 주문 관련 조회/키보드/제출을 전면 차단한다(취소·정정은 별도 경로).
  const effectiveEnabled = enabled && !orderUnsupported && !orderProductPending;
  const instrumentKey = orderInstrumentKey(market, code, exchange, session);
  const { authenticated, mode } = useAuth();
  const liveOrders = useLiveOrders();
  const { provider, profile, providerLabel, setProvider, hydrated, selectionRevision } = useExecutionBroker();
  const [storedState, dispatch] = useReducer(reducer, { ...INITIAL_STATE, instrumentKey });
  // 렌더 동기 게이트: 전환 프레임에서도 이전 대상의 입력 상태가 화면·조회·제출로
  // 새어 나가지 않는다. effect 정리가 끝나기 전 첫 렌더부터 빈 상태를 쓴다.
  const instrumentCurrent = storedState.instrumentKey === instrumentKey;
  const scopedState = instrumentCurrent
    ? storedState
    : resetOrderStateForInstrument(storedState, instrumentKey);
  const lockKey = orderResultLockKey(provider, profile, market, code);
  const lockVersion = useSyncExternalStore(subscribeOrderResultLock, () => readOrderResultLock(lockKey), () => 0);
  const checkInFlight = useRef(false);
  const [checkingOrders, setCheckingOrders] = useReducer((_old: boolean, next: boolean) => next, false);
  const [unlockCheck, setUnlockCheck] = useReducer((_old: { key: string; version: number } | null, next: { key: string; version: number } | null) => next, null);
  const currentLockKey = useRef(lockKey);
  currentLockKey.current = lockKey;
  // 확인 모달을 기다리는 동안 서버 대사 잠금이 도착할 수 있다 — 최신값을 ref 로 유지한다.
  const reconcileRef = useRef(reconcile);
  reconcileRef.current = reconcile;
  useEffect(() => { setUnlockCheck(null); }, [lockKey]);
  const executionKey = JSON.stringify([provider, profile, selectionRevision, hydrated, authenticated, mode]);
  const orderCapabilityKey = JSON.stringify([executionKey, market, code, scopedState.side, effectiveEnabled]);
  const latestCapabilityKey = useRef(orderCapabilityKey);
  latestCapabilityKey.current = orderCapabilityKey;
  // 렌더부터 제외한다. effect의 정리/재조회가 실행되기 전에도 이전 정책을
  // 검증·거래소 버튼·preview 입력으로 사용할 수 없다.
  const state = scopedOrderState(storedState, instrumentKey, orderCapabilityKey);
  const brokerCapabilities = state.orderCapability?.broker === provider && state.orderCapability?.profile === profile
    ? state.orderCapability.broker_capabilities : undefined;
  const confirmationRef = useRef<((accepted: boolean) => void) | null>(null);
  const capabilitySelection = useRef({ manual: false, venue: "" as LsVenue, invalid: false });
  capabilitySelection.current = { manual: state.venueManual, venue: state.lsVenue, invalid: state.venueInvalid };
  const requestOptions = useMemo<MutationRequestOptions>(() => ({ headers: { "X-Execution-Broker": provider, "X-Execution-Profile": profile } }), [provider, profile]);
  useEffect(() => {
    if (!effectiveEnabled || !hydrated || !code) return;
    let cancelled = false;
    dispatch({ type: "patch", patch: { orderCapability: null } });
    const refresh = async () => {
      try {
        const capability = await getOrderCapability(market, code, state.side, requestOptions);
        if (cancelled || latestCapabilityKey.current !== orderCapabilityKey ||
            capability.broker !== provider || capability.profile !== profile ||
            capability.stock_code !== code || capability.action !== state.side) return;
        const choice = capabilitySelection.current;
        const explicit = market === "kr" && capability.routing_mode === "explicit_exchange";
        const invalid = explicit && (choice.invalid || (choice.manual && !capability.allowed_venues.includes(choice.venue)));
        if (invalid) resetOrderConfirmation(market);
        dispatch({ type: "patch", patch: { orderCapabilityKey, orderCapability: capability, ...(explicit ? { venueInvalid: invalid } : {}),
          ...(explicit && !choice.manual ? { lsVenue: (capability.default_venue || "") as LsVenue } : {}),
        } });
      } catch {
        if (!cancelled && latestCapabilityKey.current === orderCapabilityKey) {
          dispatch({ type: "patch", patch: { orderCapability: null } });
        }
      }
    };
    void refresh();
    const timer = window.setInterval(() => void refresh(), 5_000);
    return () => { cancelled = true; window.clearInterval(timer); };
  }, [code, effectiveEnabled, hydrated, instrumentKey, market, requestOptions, state.side, provider, profile, orderCapabilityKey]);
  const confirmOrder = useCallback((accepted: boolean) => {
    confirmationRef.current?.(accepted); confirmationRef.current = null;
    dispatch({ type: "patch", patch: { confirmation: null } });
  }, []);
  useEffect(() => () => { confirmationRef.current?.(false); confirmationRef.current = null; }, []);
  const instrumentRef = useRef("");
  const prefillRef = useRef<DeskPrefillRequest | null>(null);
  const priceEditedRef = useRef(false);

  useEffect(() => {
    if (instrumentRef.current === instrumentKey) return;
    instrumentRef.current = instrumentKey;
    confirmationRef.current?.(false);
    confirmationRef.current = null;
    prefillRef.current = null;
    priceEditedRef.current = false;
    dispatch({ type: "instrument", instrumentKey });
  }, [instrumentKey]);

  // 종목 선택 직후에는 목록만 먼저 도착하고 가격 프레임은 뒤늦게 올 수 있다.
  // 사용자가 아직 값을 넣지 않은 경우에만 첫 실측가를 시드한다. 전환 프레임에서는
  // 이전 대상의 lastPrice 로 시드하지 않도록 기다린다.
  useEffect(() => {
    if (!instrumentCurrent || priceEditedRef.current || state.submitting || state.confirmation || !(lastPrice && lastPrice > 0)) return;
    if (state.price === initialPrice(market, lastPrice)) return;
    dispatch({ type: "patch", patch: { price: initialPrice(market, lastPrice) } });
  }, [instrumentCurrent, lastPrice, market, state.price, state.submitting, state.confirmation]);

  useEffect(() => {
    if (!instrumentCurrent || symbolUnconfirmed || !prefilledPrice || !(prefilledPrice.price > 0) || prefillRef.current === prefilledPrice) {
      return;
    }
    prefillRef.current = prefilledPrice;
    priceEditedRef.current = true;
    dispatch({
      type: "patch",
      patch: { priceType: "limit", price: initialPrice(market, prefilledPrice.price), orderInputTouched: true },
    });
  }, [instrumentCurrent, market, prefilledPrice, symbolUnconfirmed]);

  useEffect(() => {
    if (market !== "us" || !enabled) return;
    const read = () => dispatch({ type: "patch", patch: { clockMs: Date.now() } });
    read();
    const timer = window.setInterval(read, 30_000);
    return () => window.clearInterval(timer);
  }, [enabled, market]);

  const usSession = state.clockMs > 0 ? usSessionAt(new Date(state.clockMs)) : null;
  const usReferenceKey =
    market === "us" && usSession && normalizeOverseasExchangeCode(exchange)
      ? `${executionKey}:${code}:${normalizeOverseasExchangeCode(exchange)}:${usSession.etDate}:${state.referenceRetry}`
      : "";
  const usEtDate = usSession?.etDate ?? "";
  const capabilitySession =
    usSession && usSession.code !== "closed"
      ? usSession.code === "premarket"
        ? "pre"
        : usSession.code
      : null;
  const capabilityKey =
    market === "us" && capabilitySession
      ? `${executionKey}:${capabilitySession}:${code}`
      : "";

  useEffect(() => {
    if (!effectiveEnabled || market !== "us" || !capabilitySession || !capabilityKey) {
      return;
    }
    let cancelled = false;
    dispatch({
      type: "patch",
      patch: { usCapability: { key: capabilityKey, value: null, error: null } },
    });
    void getOverseasBrokerCapabilities(capabilitySession)
      .then((value) => {
        if (!cancelled) {
          dispatch({
            type: "patch",
            patch: { usCapability: { key: capabilityKey, value, error: null } },
          });
        }
      })
      .catch((error) => {
        if (!cancelled) {
          dispatch({
            type: "patch",
            patch: {
              usCapability: {
                key: capabilityKey,
                value: null,
                error: screenErrorMessage(error, "미장 브로커 지원 정책 조회 실패"),
              },
            },
          });
        }
      });
    return () => {
      cancelled = true;
    };
  }, [capabilityKey, capabilitySession, effectiveEnabled, market]);

  useEffect(() => {
    if (
      !effectiveEnabled ||
      market !== "us" ||
      !brokerCapabilities?.overseas_reference ||
      !authenticated ||
      !code ||
      !usEtDate ||
      !usReferenceKey
    ) {
      return;
    }
    let cancelled = false;
    const regular = normalizeOverseasExchangeCode(exchange);
    if (!regular) return;
    dispatch({ type: "patch", patch: { usReference: null } });
    const productType = productTypeForOverseasMarket(regular);
    void Promise.all([
      getOverseasSearchInfo(productType, code, mode),
      getOverseasHolidayCalendar(usEtDate.replaceAll("-", ""), mode),
    ]).then(([info, calendar]) => {
      if (cancelled) return;
      const holiday =
        calendar.supported
          ? !calendar.markets.some((row) => row.productTypeCode === productType)
          : null;
      const notes = [
        info.message,
        calendar.message,
      ].filter((value): value is string => Boolean(value));
      dispatch({
        type: "patch",
        patch: {
          usReference: {
            key: usReferenceKey,
            daytimeSupported: info.info?.daytimeTradingSupported ?? null,
            holiday,
            note: notes.join(" · ") || null,
          },
        },
      });
    }).catch((error) => {
      if (cancelled) return;
      dispatch({
        type: "patch",
        patch: {
          usReference: {
            key: usReferenceKey,
            daytimeSupported: null,
            holiday: null,
            note: screenErrorMessage(error, "미장 주문 참조정보 조회 실패"),
          },
        },
      });
    });
    return () => {
      cancelled = true;
    };
  }, [authenticated, code, effectiveEnabled, exchange, market, mode, brokerCapabilities?.overseas_reference, usEtDate, usReferenceKey]);

  const parsedPrice = parseOrderPrice(state.price, market);
  const quantity = Number.parseInt(state.quantity.replaceAll(",", ""), 10) || 0;
  const effectivePrice =
    state.priceType === "market"
      ? (lastPrice ?? 0)
      : Number.isFinite(parsedPrice)
        ? parsedPrice
        : 0;
  // 조회 키와 deferred 값 모두 실제 요청 가격을 따른다. 국장 시장가는 항상 0.
  const buyablePrice = market === "kr" && state.priceType === "market" ? 0 : effectivePrice;
  const deferredPrice = useDeferredValue(buyablePrice);
  const brokerReady =
    effectiveEnabled &&
    !!brokerCapabilities && (!brokerCapabilities.requires_account_auth || authenticated);
  const buyableKey = JSON.stringify([
    executionKey, market, code, exchange, session, capabilitySession, state.side,
    state.priceType, buyablePrice, state.lsVenue, account?.accountNo, account?.productCode,
  ]);
  const buyableDisplayKey = JSON.stringify([
    executionKey, market, code, exchange, session, capabilitySession, state.side,
    state.priceType, state.lsVenue, account?.accountNo, account?.productCode,
  ]);
  const buyableEligible = instrumentCurrent && brokerReady && state.side === "BUY" && !!code &&
    (market !== "us" || !!normalizeOverseasExchangeCode(exchange)) &&
    ((market === "kr" && state.priceType === "market") || buyablePrice > 0);
  const buyableCurrent = buyableEligible && state.buyableKey === buyableKey;
  const currentBuyable = buyableCurrent && !state.buyableLoading ? state.buyable : null;
  const buyableLoading = buyableEligible && (!buyableCurrent || state.buyableLoading);
  const displayBuyable = buyableEligible && state.buyableDisplay?.key === buyableDisplayKey
    ? state.buyableDisplay.value : null;
  const currentReference = effectiveEnabled && brokerCapabilities?.overseas_reference &&
    state.usReference?.key === usReferenceKey ? state.usReference : null;

  useEffect(() => {
    if (!buyableEligible) {
      dispatch({
        type: "patch",
        patch: { buyable: null, buyableLoading: false, buyableError: null },
      });
      return;
    }
    // deferred price가 이전 입력을 가리키는 렌더에서는 이전 가격으로 다시 묻지 않는다.
    if (deferredPrice !== buyablePrice) return;
    let cancelled = false;
    dispatch({ type: "patch", patch: { buyableKey, buyable: null, buyableLoading: true,
      buyableErrorKey: buyableDisplayKey,
      buyableError: state.buyableErrorKey === buyableDisplayKey ? state.buyableError : null } });
    const request = getOrderBuyable({
      market,
      stockCode: code,
      price: deferredPrice,
      ...(market === "us"
        ? { exchange: overseasOrderExchangeForRoute(exchange, "order"), session: capabilitySession ?? undefined }
        : {}),
    }).then((response) => {
      if ((response.status !== "success" && !response.stale) || !response.data) {
        throw new Error(screenText(response.message, "매수 가능 수량 조회 실패"));
      }
      return {
        amount: response.data.amount, quantity: response.data.quantity_state === "unavailable" ? null : response.data.quantity,
        estimated: response.data.quantity_state === "estimated",
        ...(response.stale ? { staleReason: response.stale_reason || "이전 조회 자료" } : {}),
      };
    });
    void request
      .then((buyable: Buyable) => {
        if (!cancelled) {
          dispatch({ type: "patch", patch: { buyableKey, buyable,
            buyableDisplay: { key: buyableDisplayKey, value: buyable },
            buyableError: buyable.staleReason ? "매수 가능 조회 지연" : null } });
        }
      })
      .catch(() => {
        if (!cancelled) {
          dispatch({
            type: "patch",
            patch: {
              buyable: null,
              buyableError:
                "매수 가능 수량 조회 실패",
            },
          });
        }
      })
      .finally(() => {
        if (!cancelled) {
          dispatch({ type: "patch", patch: { buyableLoading: false } });
        }
      });
    return () => {
      cancelled = true;
    };
  }, [buyableEligible, capabilitySession, code, deferredPrice, buyablePrice, exchange, market, mode, buyableKey, buyableDisplayKey, state.buyableRetry]);

  // 부재는 미확인, 지연은 마지막 확인 수량을 상한으로 유지한다.
  const sellQuantityKnown = !!account;
  const quantityPending = state.side === "BUY"
    ? !currentBuyable || currentBuyable.quantity === null || !!currentBuyable.staleReason
    : !sellQuantityKnown || !!account.stale;
  const maxQuantity = state.side === "BUY"
    ? (currentBuyable?.quantity ?? 0)
    : sellQuantityKnown ? (position?.orderableQty ?? position?.qty ?? 0) : 0;
  const ratioContext = JSON.stringify([buyableKey, maxQuantity, buyableLoading, brokerReady]);
  const latestRatioContext = useRef(ratioContext);
  latestRatioContext.current = ratioContext;
  const applyRatio = useCallback(
    (ratio: number) => {
      if (!instrumentCurrent || latestRatioContext.current !== ratioContext || maxQuantity <= 0) return;
      const next = ratio >= 1 ? maxQuantity : Math.max(1, Math.floor(maxQuantity * ratio));
      dispatch({ type: "patch", patch: { quantity: String(next), orderInputTouched: true } });
    },
    [instrumentCurrent, maxQuantity, ratioContext],
  );

  useEffect(() => {
    if (!effectiveEnabled || symbolUnconfirmed || keyboardShortcuts === false) return;
    const handler = (event: KeyboardEvent) => {
      if (event.metaKey || event.ctrlKey || event.altKey) return;
      const target = event.target as HTMLElement | null;
      if (
        target?.tagName === "INPUT" ||
        target?.tagName === "TEXTAREA" ||
        target?.tagName === "SELECT" ||
        target?.isContentEditable
      ) {
        return;
      }
      switch (event.key.toLowerCase()) {
        case "b": dispatch({ type: "patch", patch: { side: "BUY" } }); break;
        case "s": dispatch({ type: "patch", patch: { side: "SELL" } }); break;
        case "1": applyRatio(0.25); break;
        case "2": applyRatio(0.5); break;
        case "3": applyRatio(1); break;
        case "+":
        case "=":
          dispatch({ type: "patch", patch: { quantity: String(quantity + 1), orderInputTouched: true } });
          break;
        case "-":
          dispatch({ type: "patch", patch: { quantity: String(Math.max(1, quantity - 1)), orderInputTouched: true } });
          break;
      }
    };
    window.addEventListener("keydown", handler);
    return () => window.removeEventListener("keydown", handler);
  }, [symbolUnconfirmed, applyRatio, effectiveEnabled, keyboardShortcuts, quantity]);

  const usRoute = usRouteAt(
    state.clockMs,
    currentReference,
    !!brokerCapabilities?.overseas_reference,
    provider,
  );
  const currentCapability =
    state.usCapability?.key === capabilityKey ? state.usCapability : null;
  const sessionPolicy = currentCapability?.value?.policy ?? null;
  const venue = domesticVenueFor(brokerCapabilities?.routing_mode, session, state.lsVenue);
  const supportedOrderTypes = state.orderCapability?.supported_order_types ?? ["limit"];
  const venueTypeInvalid = !!(venue && state.orderCapability?.venue_order_types?.[venue] && !state.orderCapability.venue_order_types[venue].includes(state.priceType));
  useEffect(() => { if (venueTypeInvalid && !state.dryRun) resetOrderConfirmation(market); }, [market, state.dryRun, venueTypeInvalid]);
  const disabledReason = !enabled
    ? "주문을 사용할 수 없습니다"
    : market === "us" && !normalizeOverseasExchangeCode(exchange)
      ? "거래소 확인 필요"
    : market === "us" && capabilitySession && (!currentCapability || (!currentCapability.value && !currentCapability.error))
        ? "해외 주문 가능 여부 확인 중"
        : market === "us" && currentCapability?.error
          ? "해외 주문 가능 여부 조회 실패"
          : market === "us" && currentCapability?.value && !currentCapability.value.overseas
            ? `${providerLabel} 해외 주문 미지원`
            : market === "us" && usRoute.route === "order-resv" && currentCapability?.value && !currentCapability.value.reservation
              ? "선택한 증권사는 예약 주문을 지원하지 않습니다"
            : market === "us" && sessionPolicy && !sessionPolicy.enabled
              ? "현재 세션 주문 불가"
            : market === "us" && state.orderCapability?.block_reason === "broker_order_window_closed"
              ? "브로커 주문 접수 시간이 아닙니다"
      : !brokerReady
        ? brokerCapabilities?.requires_account_auth
          ? "한국투자증권 인증 후 주문할 수 있습니다"
          : `${providerLabel} 실행 계좌를 확인해 주세요`
        : market === "us" && !usRoute.route
          ? usRoute.label
          : null;

  const mutationOptions = useMemo<MutationRequestOptions>(
    () => ({
      headers: { ...requestOptions.headers, ...(mode === "prod" && state.confirmLive && !state.dryRun ? { "X-Confirm-Live": "yes" } : {}) },
      dryRun: state.dryRun,

    }),
    [mode, requestOptions, state.confirmLive, state.dryRun],
  );

  const setError = useCallback((error: string | null, symbol = code) => {
    if (orderResultIndeterminate(error)) lockOrderResult(orderResultLockKey(provider, profile, market, symbol));
    dispatch({ type: "patch", patch: { error, message: null } });
  }, [code, provider, profile, market]);

  const checkOrders = useCallback(async () => {
    if (checkInFlight.current || !onCheckOrders) return;
    const checkedVersion = readOrderResultLock(lockKey);
    checkInFlight.current = true; setCheckingOrders(true);
    try {
      const success = await onCheckOrders();
      if (currentLockKey.current !== lockKey) return;
      if (success === "history_unsupported") {
        if (readOrderResultLock(lockKey) === checkedVersion) setUnlockCheck({ key: lockKey, version: checkedVersion });
      } else if (success === "server_locked") {
        // D1 — 서버 대사/잠금이 남아 있으면 주문 GET 성공만으로 해제하지 않는다.
        dispatch({ type: "patch", patch: { error: null, message: "증권사 잠금이 남아 있습니다 · 관리자 확인이 필요합니다" } });
      } else if (success === true) {
        clearOrderResultLock(lockKey, checkedVersion);
        dispatch({ type: "patch", patch: { error: null, message: "주문 내역을 확인했습니다" } });
      } else setError("주문 내역 조회 실패 · 다시 확인해 주세요");
    } catch {
      if (currentLockKey.current === lockKey) setError("주문 내역 조회 실패 · 다시 확인해 주세요");
    } finally { checkInFlight.current = false; setCheckingOrders(false); }
  }, [lockKey, onCheckOrders, setError]);

  const confirmResultUnlock = useCallback((accepted: boolean) => {
    if (accepted && unlockCheck?.key === lockKey && readOrderResultLock(lockKey) === unlockCheck.version) {
      clearOrderResultLock(lockKey, unlockCheck.version);
      dispatch({ type: "patch", patch: { error: null, message: "주문 결과를 확인했습니다" } });
    }
    setUnlockCheck(null);
  }, [lockKey, unlockCheck]);

  const symbolUnconfirmedRef = useRef(symbolUnconfirmed);
  symbolUnconfirmedRef.current = symbolUnconfirmed;
  const validate = useCallback((): string | null => {
    if (!instrumentCurrent) return "종목 정보를 확인하는 중입니다";
    if (symbolUnconfirmedRef.current) return WATCHLIST_SYMBOL_UNCONFIRMED;
    if (market === "kr" && !code) return "종목코드를 확인해 주세요";
    if (!state.dryRun && !liveOrders.enabled) return liveOrders.message;
    if (readOrderResultLock(lockKey)) return ORDER_RESULT_LOCK_MESSAGE;
    if (reconcileBlocksSend(reconcile?.status, code)) {
      return "대사 잠금이 남아 있습니다 · 증권사 확인과 관리자 재개 전에는 주문할 수 없습니다";
    }
    if (!hydrated) return "실행 계좌 설정 복원 중";
    const typeReason = orderSubmissionTypeReason({
      market, priceType: state.priceType, supportedOrderTypes,
      disabledReason, blockReason: state.orderCapability?.block_reason, venueTypeInvalid,
    });
    if (typeReason) return typeReason;
    if (market === "kr" && state.orderCapability?.routing_mode === "explicit_exchange") {
      if (state.venueInvalid) return "선택한 거래소가 현재 허용되지 않습니다. 거래소를 다시 선택해 주세요";
      if (!venue || !state.orderCapability.allowed_venues.includes(venue)) return "현재 주문 가능한 거래소를 확인하거나 선택해 주세요";
    }
    if (!brokerCapabilities) return "주문 거래소 정책 확인 중";
    if (!(lastPrice && lastPrice > 0)) return "실시간 현재가 동기화 후 주문할 수 있습니다";
    if (quantity <= 0) return "주문 수량을 1주 이상 입력해 주세요";
    if (state.priceType === "limit" && effectivePrice <= 0) return "지정가 주문 가격을 확인해 주세요";
    if (state.side === "BUY" && !currentBuyable) return "매수 가능 수량 확인 중";
    if (state.side === "BUY" && currentBuyable && !currentBuyable.estimated && currentBuyable.quantity !== null && quantity > currentBuyable.quantity) {
      return "매수 가능 수량을 초과했습니다";
    }
    if (state.side === "SELL" && !sellQuantityKnown) return "보유 수량 확인 중";
    if (state.side === "SELL" && sellQuantityKnown && maxQuantity <= 0) return "매도 가능한 실제 보유 수량이 없습니다";
    if (state.side === "SELL" && sellQuantityKnown && quantity > maxQuantity) return "실제 보유 수량을 초과했습니다";
    if (mode === "prod" && !state.dryRun && !state.confirmLive) {
      return "실전 주문 동의 또는 주문 점검을 선택해 주세요";
    }
    return null;
  }, [code, instrumentCurrent, symbolUnconfirmed, liveOrders.enabled, liveOrders.message, lockKey, reconcile, supportedOrderTypes, venueTypeInvalid, hydrated, market, brokerCapabilities, venue, state.orderCapability, state.venueInvalid, disabledReason, effectivePrice, lastPrice, maxQuantity, sellQuantityKnown, mode, quantity, currentBuyable, state.confirmLive, state.dryRun, state.priceType, state.side]);
  const submitDisabledReason = validate();

  const refreshAfterMutation = useCallback(async () => {
    await clearAccountCache();
    await new Promise((resolve) => window.setTimeout(resolve, 1_200));
    onRefresh();
  }, [market, onRefresh]);

  const requestPrice = state.priceType === "market" ? 0 : effectivePrice;
  const fingerprint = JSON.stringify([market, code, symbolUnconfirmed, provider, profile, selectionRevision, hydrated, venue, state.side, state.priceType, quantity, requestPrice, state.dryRun, state.confirmLive, state.orderCapability?.capability_revision, usRoute.route, capabilitySession, state.usCapability?.key, state.usCapability?.value?.policy]);
  const closedRevision = useRef<string | null>(null);
  useEffect(() => {
    // 조회 전용 상품은 panelVenue 사전점검 HTTP 를 전면 차단한다.
    if (!effectiveEnabled || orderUnsupported || orderProductPending) return;
    // 기본 수량·실시간 현재가 시드는 주문 입력이 아니다(모바일 티켓이 닫혀 있어도 실행됨).
    if (!state.orderInputTouched) return;
    if (symbolUnconfirmed || !hydrated || market !== "kr" || state.orderCapability?.routing_mode !== "sor_supported" || !code || quantity <= 0 || (state.priceType === "limit" && requestPrice <= 0)) return;
    const revision = state.orderCapability.capability_revision;
    if (closedRevision.current && closedRevision.current.split("|")[0] === revision) {
      // 장 마감 등 서버가 거절한 상태에서는 종목·주기를 바꿔도 같은 400 을 반복하지 않는다.
      dispatch({ type: "patch", patch: { panelVenue: { fingerprint, venue: null, reason: closedRevision.current.split("|")[1] } } });
      return;
    }
    const abort = new AbortController();
    const timer = window.setTimeout(() => {
      const snapshot: OrderResolutionRequest = { operation: "new", market, stock_code: code, action: state.side, quantity, price: Math.round(requestPrice), order_type: state.priceType, requested_venue: venue };
      void previewOrder(snapshot, { ...requestOptions, signal: abort.signal }).then((resolution) => {
        if (!abort.signal.aborted) dispatch({ type: "patch", patch: { panelVenue: { fingerprint, venue: resolution.resolved_venue } } });
      }).catch((e: unknown) => {
        // 실패를 대기 상태로 남기지 않는다. 입력 변경·제출 시 기존 권위 조회는 유지한다.
        if (abort.signal.aborted) return;
        const rejected = (e as { statusCode?: number })?.statusCode === 400 && e instanceof Error ? e.message : undefined;
        if (rejected) closedRevision.current = `${revision}|${rejected}`;
        dispatch({ type: "patch", patch: { panelVenue: { fingerprint, venue: null, reason: rejected } } });
      });
    }, 250);
    return () => { window.clearTimeout(timer); abort.abort(); };
  }, [code, requestPrice, fingerprint, hydrated, market, quantity, symbolUnconfirmed, requestOptions, state.orderInputTouched, state.orderCapability?.routing_mode, state.orderCapability?.capability_revision, state.priceType, state.side, venue, effectiveEnabled, orderUnsupported, orderProductPending]);
  const latestFingerprint = useRef(fingerprint);
  latestFingerprint.current = fingerprint;
  const skipRef = useRef(false);
  skipRef.current = state.skipConfirmation;
  useEffect(() => { confirmOrder(false); }, [fingerprint, confirmOrder]);
  const resolveAndConfirm = useCallback(async (snapshot: OrderResolutionRequest, title: string, originalVenue?: string): Promise<OrderResolution | null> => {
    const captured = latestFingerprint.current;
    const capability = await getOrderCapability(market, snapshot.stock_code, snapshot.action, requestOptions);
    if (snapshot.operation === "new" && capability.routing_mode === "explicit_exchange" && market === "kr" && !capability.allowed_venues.includes(snapshot.requested_venue ?? "")) {
      if (!state.dryRun) resetOrderConfirmation(market);
      throw new Error("선택 거래소가 무효입니다. 다시 선택하고 주문을 확인해 주세요");
    }
    const resolution = await previewOrder(snapshot, requestOptions);
    if (!resolution.capability_revision) throw new Error("주문 정책 버전을 확인할 수 없습니다");
    if (resolution.blocked) throw new Error(resolution.block_reason || "주문을 접수할 수 없습니다");
    if (latestFingerprint.current !== captured) throw new Error("주문 정보가 변경되었습니다. 다시 확인해 주세요");
    if (state.dryRun) return resolution;
    const known = ["confirmed", "rule_projected"].includes(resolution.capability.basis) && resolution.capability.calendar_state === "KnownOpen" && (market !== "kr" || resolution.capability.nxt_membership !== "Unknown");
    const scope = resolution.capability.confirmation_scope_id;
    const marketOrder = snapshot.order_type === "market";
    const skip = snapshot.operation === "new" && canSkipOrderConfirmation(market, scope, known, marketOrder, hydrated);
    const consentRevision = orderConfirmationRevision();
    let remember = false;
    if (!skip) {
      const allowSkip = snapshot.operation === "new" && known && !!scope && !marketOrder && hydrated;
      const accepted = await new Promise<boolean>((resolve) => {
        confirmationRef.current = resolve;
        dispatch({ type: "patch", patch: { skipConfirmation: false, confirmation: { title, name: snapshot.operation === "new" ? name : "원주문", code: snapshot.stock_code, side: snapshot.action, quantity: snapshot.quantity, price: resolution.normalized_price, amount: (resolution.normalized_price || effectivePrice) * snapshot.quantity, resolution: resolution.resolved_venue ? resolution : { ...resolution, resolved_venue: originalVenue || "" }, allowSkip } } });
      });
      if (!accepted) return null;
      remember = allowSkip && skipRef.current;
    }
    const checked = await previewOrder(snapshot, requestOptions);
    if (latestFingerprint.current !== captured || orderConfirmationRevision() !== consentRevision || checked.capability_revision !== resolution.capability_revision) {
      resetOrderConfirmation(market);
      throw new Error("거래일·거래소 또는 주문 정책이 변경되었습니다. 다시 확인해 주세요");
    }
    if (remember) rememberOrderConfirmation(market, scope);
    return checked;
  }, [effectivePrice, hydrated, market, name, requestOptions, state.dryRun]);

  const submit = useCallback(async () => {
    // 조회 전용 상품은 제출 경로에 절대 진입하지 않는다.
    if (orderUnsupported || orderProductPending) return;
    const invalid = validate();
    if (invalid) {
      setError(invalid);
      return;
    }
    dispatch({ type: "patch", patch: { submitting: true, error: null, message: null } });
    let sent = false;
    try {
      const snapshot: OrderResolutionRequest = Object.freeze({ operation: "new", market, stock_code: code, action: state.side, quantity, price: state.priceType === "market" ? 0 : market === "kr" ? Math.round(effectivePrice) : Number(effectivePrice.toFixed(2)), order_type: state.priceType, requested_venue: market === "kr" ? venue : overseasOrderExchangeForRoute(exchange, usRoute.route!) });
      const resolution = await resolveAndConfirm(snapshot, "신규 주문 확인");
      if (!resolution) return;
      if (symbolUnconfirmedRef.current) { setError(WATCHLIST_SYMBOL_UNCONFIRMED); return; }
      if (readOrderResultLock(orderResultLockKey(provider, profile, market, snapshot.stock_code))) { setError(ORDER_RESULT_LOCK_MESSAGE); return; }
      // 확인 모달 대기 중 도착한 서버 대사 잠금 — 전송 0회로 막는다.
      if (reconcileBlocksSend(reconcileRef.current?.status, snapshot.stock_code)) {
        setError("대사 잠금이 남아 있습니다 · 증권사 확인과 관리자 재개 전에는 주문할 수 없습니다");
        return;
      }
      const request: OrderRequest = {
        market,
        stock_code: code,
        stock_name: name,
        action: state.side,
        order_type: state.priceType,
        price: state.priceType === "limit" ? (market === "kr" ? Math.round(effectivePrice) : resolution.normalized_price) : undefined,
        quantity,
        capability_revision: resolution.capability_revision,
        signal_reason: "신 데스크 수동 주문",
        venue: market === "kr" ? venue : snapshot.requested_venue,
        ...(market === "us"
          ? {
              route_kind: usRoute.route!,
              ...(brokerCapabilities?.overseas_session_field && capabilitySession ? { session: capabilitySession } : {}),
            }
          : {}),
      };
      sent = true;
      const response = await executeOrder(request, mutationOptions);
      if (response.status !== "success") {
        throw response;
      }
      const dryRun = Boolean(response.dry_run);
      dispatch({
        type: "patch",
        patch: {
          message: dryRun
            ? `주문 점검 완료: ${state.side === "BUY" ? "매수" : "매도"} 주문은 실제로 전송되지 않았습니다`
            : `${state.side === "BUY" ? "매수" : "매도"} 주문이 접수되었습니다`,
        },
      });
      sent = false; // A successful response already established the outcome.
      if (!dryRun) await refreshAfterMutation();
    } catch (error) {
      if (!state.dryRun) resetOrderConfirmation(market);
      setError(
        sent ? orderMutationError(error) : formatMutationErrorMessage(error, "주문 처리 중 오류가 발생했습니다"),
      );
    } finally {
      dispatch({ type: "patch", patch: { submitting: false } });
    }
  }, [provider, profile, resolveAndConfirm, capabilitySession, code, effectivePrice, exchange, market, mutationOptions, name, brokerCapabilities?.overseas_session_field, quantity, refreshAfterMutation, setError, state.dryRun, state.priceType, state.side, usRoute.route, orderUnsupported, orderProductPending, validate, venue]);

  const requireMutationSafety = useCallback((label: string): boolean => {
    if (!state.dryRun && !liveOrders.enabled) { setError(liveOrders.message); return false; }
    if (disabledReason) {
      setError(disabledReason);
      return false;
    }
    if (mode === "prod" && !state.dryRun && !state.confirmLive) {
      setError(`실전 ${label} 전에 실전 주문 동의 또는 주문 점검을 선택해 주세요`);
      return false;
    }
    return true;
  }, [liveOrders.enabled, liveOrders.message, disabledReason, mode, setError, state.confirmLive, state.dryRun]);

  const cancel = useCallback(async (order: DeskOrder) => {
    if (!order.orderNo || !requireMutationSafety("취소")) return;
    const orderCode = market === "kr" ? normalizeDomesticOrderCode(order.code) : (order.code ?? "").trim().toUpperCase();
    if (!orderCode) { setError("원주문 종목코드 확인 실패"); return; }
    const usOrderExchange = market === "us" ? overseasOrderExchangeForRoute(order.orderVenue, usRoute.route ?? "order") : "";
    if (market === "kr" && provider === "kis" && !order.orderVenue?.trim()) {
      setError("원주문 거래소 확인 실패"); return;
    }
    const contract = orderAmendCancelContract(market, provider);
    const blocked = cancelBlockReason(order, contract);
    if (blocked) { setError(blocked); return; }
    if (market === "us" && provider !== "toss" && !usOrderExchange) {
      setError("원주문 거래소 확인 실패"); return;
    }
    dispatch({ type: "patch", patch: { actionBusy: deskOrderRowKey(order), error: null, message: null } });
    try {
      if (market === "us" && usRoute.route !== "daytime-order" && usRoute.route !== "order") {
        throw new Error("현재 세션에서는 미체결 취소 주문을 접수할 수 없습니다");
      }
      const response = await cancelOrder(
        market === "kr"
          ? { market, order_no: order.orderNo, org_no: order.orgNo ?? "", stock_code: orderCode, venue: order.orderVenue, qty: order.openQty ?? 0, ...(provider === "kis" ? { qty_all_ord_yn: "Y" as const } : {}) }
          : {
              market,
              order_no: order.orderNo,
              org_no: order.orgNo ?? "",
              stock_code: orderCode,
              venue: usOrderExchange,
              // 확인된 미체결 잔량만 보낸다. 잔량 미확인이면 0 이나 원주문량으로 대신하지 않는다.
              qty: order.openQty ?? undefined,
              route_kind: usRoute.route as "order" | "daytime-order",
              ...(brokerCapabilities?.overseas_session_field && capabilitySession ? { session: capabilitySession } : {}),
            },
        mutationOptions,
      );
      if (!response.success) throw new Error(formatMutationErrorMessage(response, "주문 취소에 실패했습니다"));
      const dryRun = Boolean(response.dry_run);
      dispatch({ type: "patch", patch: { message: dryRun ? "주문 점검 완료: 취소는 실제 전송되지 않았습니다" : "미체결 주문 취소가 접수되었습니다" } });
      if (!dryRun) await refreshAfterMutation();
    } catch (error) {
      if (!state.dryRun) resetOrderConfirmation(market);
      dispatch({ type: "patch", patch: { error: formatMutationErrorMessage(error, "주문 취소 중 오류가 발생했습니다"), message: null } });
    } finally {
      dispatch({ type: "patch", patch: { actionBusy: null } });
    }
  }, [capabilitySession, market, mutationOptions, brokerCapabilities?.overseas_session_field, refreshAfterMutation, requireMutationSafety, provider, setError, state.dryRun, usRoute.route]);

  const modify = useCallback(async (order: DeskOrder, nextQuantity: number, nextPrice: number) => {
    const orderCode = market === "kr" ? normalizeDomesticOrderCode(order.code) : (order.code ?? "").trim().toUpperCase();
    if (!orderCode) { setError("원주문 종목코드 확인 실패"); return; }
    if (readOrderResultLock(orderResultLockKey(provider, profile, market, orderCode))) { setError(ORDER_RESULT_LOCK_MESSAGE); return; }
    if (reconcileHalt(reconcile?.status) || reconcileSymbolLock(reconcile?.status, orderCode)) {
      setError("대사 잠금이 남아 있습니다 · 증권사 확인과 관리자 재개 전에는 정정할 수 없습니다");
      return;
    }
    if (!order.orderNo || !requireMutationSafety("정정")) return;
    const usOrderExchange = market === "us" ? overseasOrderExchangeForRoute(order.orderVenue, usRoute.route ?? "order") : "";
    if (market === "kr" && provider === "kis" && !order.orderVenue?.trim()) {
      setError("원주문 거래소 확인 실패"); return;
    }
    if (market === "us" && provider !== "toss" && !usOrderExchange) {
      setError("원주문 거래소 확인 실패"); return;
    }
    if (nextQuantity <= 0 || nextPrice <= 0) {
      setError("정정 수량과 가격을 확인해 주세요");
      return;
    }
    const contract = orderAmendCancelContract(market, provider);
    const quantityBlocked = modifyQuantityBlockReason(order, nextQuantity, contract);
    if (quantityBlocked) { setError(quantityBlocked); return; }
    if (!contract.modifyOnPartialFill && !isOrderProvenUnfilled(order)) { setError(MODIFY_PARTIAL_FILL_MESSAGE); return; }
    dispatch({ type: "patch", patch: { actionBusy: deskOrderRowKey(order), error: null, message: null } });
    let sent = false;
    try {
      const snapshot: OrderResolutionRequest = { operation: "modify", market, stock_code: orderCode, action: order.side === "매수" ? "BUY" : "SELL", quantity: nextQuantity, price: market === "kr" ? Math.round(nextPrice) : Number(nextPrice.toFixed(2)), order_type: "limit", order_no: order.orderNo, org_no: order.orgNo ?? "" };
      const resolution = await resolveAndConfirm(snapshot, "주문 정정 확인", market === "us" ? (usOrderExchange || undefined) : order.orderVenue);
      if (!resolution) return;
      if (readOrderResultLock(orderResultLockKey(provider, profile, market, snapshot.stock_code))) { setError(ORDER_RESULT_LOCK_MESSAGE); return; }
      // 확인 모달 대기 중 도착한 서버 대사 잠금 — 정정 전송 0회.
      if (reconcileBlocksSend(reconcileRef.current?.status, snapshot.stock_code)) {
        setError("대사 잠금이 남아 있습니다 · 증권사 확인과 관리자 재개 전에는 정정할 수 없습니다");
        return;
      }
      if (market === "us" && usRoute.route !== "daytime-order" && usRoute.route !== "order") {
        throw new Error("현재 세션에서는 미체결 정정 주문을 접수할 수 없습니다");
      }
      sent = true;
      const response = await modifyOrder(
        { market, order_no: order.orderNo, org_no: snapshot.org_no ?? "", stock_code: snapshot.stock_code, venue: market === "kr" ? order.orderVenue : usOrderExchange, action: snapshot.action, order_type: snapshot.order_type, qty: snapshot.quantity, price: snapshot.price, capability_revision: resolution.capability_revision,
          ...(market === "kr" && provider === "kis" ? { qty_all_ord_yn: order.openQty != null && snapshot.quantity === order.openQty ? "Y" as const : "N" as const } : {}),
          ...(market === "us"
            ? {
                route_kind: usRoute.route as "order" | "daytime-order",
                ...(brokerCapabilities?.overseas_session_field && capabilitySession ? { session: capabilitySession } : {}),
              }
            : {}) },
        mutationOptions,
      );
      if (!response.success) throw response;
      const dryRun = Boolean(response.dry_run);
      dispatch({ type: "patch", patch: { message: dryRun ? "주문 점검 완료: 정정은 실제 전송되지 않았습니다" : "미체결 주문 정정이 접수되었습니다" } });
      sent = false; // A successful response already established the outcome.
      if (!dryRun) await refreshAfterMutation();
    } catch (error) {
      if (!state.dryRun) resetOrderConfirmation(market);
      setError(sent ? orderMutationError(error) : formatMutationErrorMessage(error, "주문 정정 중 오류가 발생했습니다"), orderCode);
    } finally {
      dispatch({ type: "patch", patch: { actionBusy: null } });
    }
  }, [provider, profile, resolveAndConfirm, capabilitySession, market, mutationOptions, brokerCapabilities?.overseas_session_field, refreshAfterMutation, requireMutationSafety, setError, state.dryRun, usRoute.route, reconcile]);

  return {
    state: { ...state, buyable: currentBuyable, buyableLoading,
      buyableError: buyableEligible && state.buyableErrorKey === buyableDisplayKey ? state.buyableError : null,
      usReference: currentReference, usCapability: currentCapability },
    market,
    code,
    session,
    provider,
    providerLabel,
    brokerCapabilities,
    supportedOrderTypes,
    route: usRoute.route,
    routeLabel: market === "us" ? usRoute.label : venue ? `${venue} 주문` : "자동 최선집행",
    sessionPolicy,
    selectSuggestedProvider:
      market === "us" && sessionPolicy?.suggested_provider === "kis"
        ? () => setProvider("kis")
        : null,
    venue,
    brokerReady,
    disabledReason,
    symbolUnconfirmed,
    orderUnsupported,
    orderProductPending,
    orderProductError,
    onRetryProductCheck,
    submitDisabledReason,
    liveConsentRequired: mode === "prod" && !state.dryRun && !state.confirmLive,
    accountPending: !sellQuantityKnown || !!account.stale,
    quantityPending,
    maxQuantity,
    buyableEligible,
    displayBuyable,
    effectivePrice,
    estimatedAmount: effectivePrice > 0 && quantity > 0 ? effectivePrice * quantity : 0,
    resultLocked: !!lockVersion,
    checkingOrders,
    reconcile,
    resultUnlockPending: unlockCheck?.key === lockKey && unlockCheck.version === lockVersion,
    confirmResultUnlock,
    checkOrders,
    keyboardShortcutsEnabled: keyboardShortcuts !== false,
    transmissionVenue: market === "us" ? (exchange ? overseasOrderExchangeForRoute(exchange, usRoute.route ?? "order") : "") : state.orderCapability?.routing_mode === "sor_supported"
      ? !state.orderInputTouched || quantity <= 0 || (state.priceType === "limit" && requestPrice <= 0)
        ? "주문 정보 입력 필요"
        : state.panelVenue?.fingerprint === fingerprint ? state.panelVenue.venue || (state.panelVenue.reason ? orderUserReason(state.panelVenue.reason, true) : "거래소 확인 실패") : "서버 확인 중"
      : venue || (state.orderCapability?.routing_mode === "account_level" ? "계좌 최선집행 설정" : "선택 필요"),
    setSide: (side) => { if (instrumentCurrent) dispatch({ type: "patch", patch: { side } }); },
    retryReference: () => { if (instrumentCurrent) dispatch({ type: "patch", patch: { referenceRetry: state.referenceRetry + 1 } }); },
    retryBuyable: () => { if (instrumentCurrent) dispatch({ type: "patch", patch: { buyableRetry: state.buyableRetry + 1 } }); },
    setPriceType: (priceType) => { if (instrumentCurrent) dispatch({ type: "patch", patch: { priceType } }); },
    setQuantity: (value) => {
      if (!instrumentCurrent) return;
      const quantity = normalizeOrderInput(value, false);
      if (quantity !== null) dispatch({ type: "patch", patch: { quantity, quantityTouched: true, orderInputTouched: true } });
    },
    setPrice: (value) => {
      if (!instrumentCurrent) return;
      const price = normalizeOrderInput(value, market === "us");
      if (price === null) return;
      priceEditedRef.current = true;
      dispatch({ type: "patch", patch: { price, orderInputTouched: true } });
    },
    setDryRun: (dryRun) => dispatch({ type: "patch", patch: { dryRun } }),
    setConfirmLive: (confirmLive) => dispatch({ type: "patch", patch: { confirmLive } }),
    setLsVenue: (lsVenue) => dispatch({ type: "patch", patch: { lsVenue, venueManual: true, venueInvalid: false } }),
    confirmOrder,
    setSkipConfirmation: (skipConfirmation) => dispatch({ type: "patch", patch: { skipConfirmation } }),
    applyRatio,
    submit,
    cancel,
    modify,
  };
}

export function DeskTradePanel({
  presentation,
  controller,
  availableCash,
}: {
  presentation: MarketPresentation;
  controller: DeskOrderController;
  availableCash?: number | null;
}) {
  if (controller.symbolUnconfirmed) {
    return <div className="ds-card ds-card--flush">
      <div className="ds-card-head">주문</div>
      <p className="ds-ob-note" role="status">{WATCHLIST_SYMBOL_UNCONFIRMED}</p>
    </div>;
  }
  if (controller.orderUnsupported) {
    return <div className="ds-card ds-card--flush" data-testid="order-ticket-unsupported">
      <div className="ds-card-head">
        <span className="ds-data-lg" style={{ fontWeight: 600 }}>주문</span>
        <span className="ds-badge ds-badge--muted">조회 전용</span>
      </div>
      <p className="ds-ob-note" role="status">이 상품군은 데스크 주문을 지원하지 않습니다</p>
    </div>;
  }
  if (controller.orderProductPending && controller.orderProductError) {
    return <div className="ds-card ds-card--flush" data-testid="order-ticket-product-error">
      <div className="ds-card-head">
        <span className="ds-data-lg" style={{ fontWeight: 600 }}>주문</span>
        <span className="ds-badge ds-direction-info ds-badge--down">확인 실패</span>
      </div>
      <p className="ds-ob-note" role="alert">상품군을 확인하지 못했습니다</p>
      {controller.onRetryProductCheck ? (
        <button type="button" className="ds-btn ds-btn--secondary" onClick={controller.onRetryProductCheck}>다시 확인</button>
      ) : null}
    </div>;
  }
  if (controller.orderProductPending) {
    return <div className="ds-card ds-card--flush" data-testid="order-ticket-product-pending">
      <div className="ds-card-head">
        <span className="ds-data-lg" style={{ fontWeight: 600 }}>주문</span>
        <span className="ds-badge ds-badge--muted">확인 중</span>
      </div>
      <p className="ds-ob-note" role="status">상품군 확인 중입니다</p>
    </div>;
  }
  const { state } = controller;
  const sideTone = state.side === "BUY" ? "var(--ds-up)" : "var(--ds-down)";
  const money = (value: number) => `${presentation.price(value)}${controller.market === "us" ? " USD" : ""}`;
  const displayBuyable = controller.displayBuyable ?? state.buyable;
  const consentReason = controller.liveConsentRequired ? "실전 주문 동의 또는 주문 점검을 선택해 주세요" : null;
  // Background price refresh must not replace a successful quantity with loading
  // copy. Submission and ratio bounds above remain tied to the exact request key.
  const displayReason = controller.submitDisabledReason === "매수 가능 수량 확인 중" && displayBuyable
    ? !displayBuyable.estimated && displayBuyable.quantity !== null &&
        (Number.parseInt(state.quantity.replaceAll(",", ""), 10) || 0) > displayBuyable.quantity
      ? "매수 가능 수량을 초과했습니다"
      : !state.dryRun && !state.confirmLive ? "실전 주문 동의 또는 주문 점검을 선택해 주세요" : null
    : controller.submitDisabledReason;
  const shownReason = !state.quantityTouched && displayReason?.includes("수량을 초과") ? null : (displayReason ? orderUserReason(displayReason, true) : null);
  // 표시 전용 보조 안내 — 주문 차단(disabledReason/submitDisabledReason)에는
  // 절대 넣지 않는다. 구간 밖·비대상 종목이면 null 이라 아무것도 그리지 않는다.
  const blueOceanNotice =
    controller.market === "us" && state.clockMs > 0
      ? usBlueOceanQuoteNotice(controller.code, new Date(state.clockMs))
      : null;
  return (
    <div className="ds-card ds-card--flush" style={{ display: "flex", flexDirection: "column", height: "100%", minHeight: 0 }}>
      <div className="ds-card-head" style={{ padding: "var(--ds-space-xs) var(--ds-space-md)" }}>
        <span className="ds-data-lg" style={{ fontWeight: 600, flexShrink: 0, whiteSpace: "nowrap" }}>주문</span>
        <span className={`ds-badge ds-direction-info ${controller.disabledReason ? "ds-badge--muted" : "ds-badge--up"}`}>
          {controller.providerLabel} · {controller.routeLabel}
        </span>
      </div>
      <div className="ds-stack" style={{ padding: "6px var(--ds-space-md)", gap: 6, minHeight: 0, overflow: "auto" }}>
        <DeskReconcileNotices
          notices={reconcileNotices(controller.reconcile?.status, controller.code)}
          queryNote={reconcileQueryNote(controller.reconcile?.status)}
        />
        {controller.transmissionVenue ? <div className="ds-row" data-testid="order-venue"><span>전송 거래소</span><strong>{({ NAS: "나스닥", NASD: "나스닥", NYS: "뉴욕증권거래소", NYSE: "뉴욕증권거래소", AMS: "아멕스", AMEX: "아멕스" } as Record<string, string>)[controller.transmissionVenue] ?? controller.transmissionVenue}</strong></div> : <div className="ds-row" data-testid="order-exchange-unresolved">거래소 확인 필요</div>}
        {controller.transmissionVenue === "거래소 확인 실패" ? <p className="ds-hint" style={{ margin: 0 }}>주문 시 다시 확인합니다.</p> : null}
        {state.orderCapability?.basis === "rule_projected" ? <small data-testid="order-calendar-basis">거래일·세션: 규정 기준</small> : null}
        <div className="ds-row" style={{ gap: 6 }}>
          {(["BUY", "SELL"] as const).map((side) => (
            <button key={side} type="button" onClick={() => controller.setSide(side)} className="ds-btn ds-btn--sm" style={{ flex: 1, fontWeight: 700, ...(state.side === side ? { background: side === "BUY" ? "var(--ds-up-soft)" : "var(--ds-down-soft)", color: side === "BUY" ? "var(--ds-up-text)" : "var(--ds-down-text)", border: `1px solid ${side === "BUY" ? "var(--ds-up)" : "var(--ds-down)"}` } : {}) }}>
              {side === "BUY" ? "매수" : "매도"}
            </button>
          ))}
        </div>
        <div className="ds-row" style={{ gap: 6 }}>
          {controller.supportedOrderTypes.map((type) => (
            <button key={type} type="button" onClick={() => controller.setPriceType(type)} className={`ds-btn ds-btn--sm ${state.priceType === type ? "ds-btn--primary" : "ds-btn--utility"}`} style={{ flex: 1 }}>
              {type === "limit" ? "지정가" : "시장가"}
            </button>
          ))}
        </div>
        {controller.market === "kr" && state.orderCapability?.routing_mode === "explicit_exchange" ? (
          <div className="ds-stack" style={{ gap: 4 }}>
            <span className="ds-stat-label">주문 거래소</span>
            <div className="ds-row" style={{ gap: 6 }}>
              {(["KRX", "NXT"] as const).map((venue) => (
                <button key={venue} type="button" className={`ds-btn ds-btn--sm ${state.lsVenue === venue ? "ds-btn--primary" : "ds-btn--utility"}`} disabled={!state.orderCapability?.allowed_venues.includes(venue) || !!(state.orderCapability.venue_order_types?.[venue] && !state.orderCapability.venue_order_types[venue].includes(state.priceType))} onClick={() => controller.setLsVenue(venue)} style={{ flex: 1 }}>{venue}</button>
              ))}
            </div>
          </div>
        ) : null}
        {controller.market === "kr" && controller.brokerCapabilities?.routing_mode === "account_level" ? (
          <span className="ds-data-sm" style={{ color: "var(--ds-ink-muted)" }}>자동 최선집행</span>
        ) : null}
        <label className="ds-stack" style={{ gap: 4 }}>
          <span className="ds-stat-label">가격 ({controller.market === "us" ? "USD" : "원"})</span>
          <DeskOrderNumberInput value={state.price} decimals={controller.market === "us"} disabled={state.priceType === "market"} placeholder={state.priceType === "market" ? "시장가 체결" : "호가를 클릭하거나 입력"} onValueChange={controller.setPrice} />
        </label>
        <label className="ds-stack" style={{ gap: 4 }}>
          <span className="ds-stat-label">수량</span>
          <DeskOrderNumberInput value={state.quantity} placeholder="주문 수량" onValueChange={controller.setQuantity} />
        </label>
        <div className="ds-row" style={{ gap: 6 }}>
          {[0.25, 0.5, 1].map((ratio) => (
            <button key={ratio} type="button" className="ds-btn ds-btn--sm ds-btn--utility" disabled={controller.maxQuantity <= 0} onClick={() => controller.applyRatio(ratio)} style={{ flex: 1, ...(state.buyableLoading && displayBuyable?.quantity && displayBuyable.quantity > 0 ? { opacity: 1 } : {}) }}>
              {ratio === 1 ? "최대" : `${ratio * 100}%`}
            </button>
          ))}
        </div>
        <div className="ds-row" style={{ justifyContent: "space-between" }}><span className="ds-stat-label">주문 가능</span><span className="ds-data-sm">{displayBuyable ? displayBuyable.quantity === null ? "계산 불가" : displayBuyable.staleReason ? `확인 중 · 마지막 확인 ${presentation.qty(displayBuyable.quantity)}주` : `${displayBuyable.estimated ? "계산값 " : ""}${presentation.qty(displayBuyable.quantity)}주` : state.buyableLoading ? "계산 중" : (controller.supportedOrderTypes?.length === 0 || state.orderCapability?.block_reason || (controller.disabledReason && (controller.buyableEligible !== undefined || controller.quantityPending || controller.maxQuantity <= 0))) ? "주문 불가" : state.buyableError ? "조회 실패" : (state.side === "BUY" && controller.buyableEligible === false) ? "—" : controller.quantityPending ? "확인 중" : `${presentation.qty(controller.maxQuantity)}주`}</span></div>
        <div className="ds-row" style={{ justifyContent: "space-between" }}><span className="ds-stat-label">예상 주문금액</span><span className="ds-data-lg" style={{ fontWeight: 700, color: controller.estimatedAmount > 0 ? sideTone : "var(--ds-ink-muted)" }}>{controller.estimatedAmount > 0 ? money(Math.round(controller.estimatedAmount * 100) / 100) : "—"}</span></div>
        {availableCash != null ? <div className="ds-row" style={{ justifyContent: "space-between" }}><span className="ds-stat-label">계좌 현금</span><span className="ds-data-sm">{controller.accountPending ? "확인 중" : money(availableCash)}</span></div> : null}
        <div className="ds-row" style={{ flexWrap: "wrap" }}>
          <label className="ds-row ds-data-sm"><input type="checkbox" checked={state.dryRun} onChange={(event) => controller.setDryRun(event.target.checked)} /> 주문 점검 (전송 안 함)</label>
          <label className="ds-row ds-data-sm"><input type="checkbox" checked={state.confirmLive} onChange={(event) => controller.setConfirmLive(event.target.checked)} /> 실전 주문 동의</label>
        </div>
        {controller.market === "us" && controller.sessionPolicy && !controller.sessionPolicy.enabled ? <div className="ds-ob-note">현재 세션 주문 불가</div> : null}
        {blueOceanNotice ? (
          <div className="ds-ob-note" data-testid="trade-panel-blueocean-notice" title={blueOceanNotice.detail}>
            {blueOceanNotice.shortLabel}
          </div>
        ) : null}
        {controller.selectSuggestedProvider ? <button className="ds-btn ds-btn--sm ds-btn--utility" type="button" onClick={controller.selectSuggestedProvider}>한국투자증권으로 전환</button> : null}
        {controller.market === "us" && state.usReference?.holiday === null ? (
          <div className="ds-row">
            <span className="ds-ob-note">장 달력 확인 실패</span>
            <button type="button" className="ds-btn ds-btn--sm ds-btn--utility" onClick={controller.retryReference}>장 달력 다시 조회</button>
          </div>
        ) : controller.market === "us" && state.usReference && state.usReference.daytimeSupported === null && state.usReference.note ? (
          <div className="ds-row" data-testid="us-reference-info-error">
            <span className="ds-ob-note">{state.usReference.note}</span>
            <button type="button" className="ds-btn ds-btn--sm ds-btn--utility" onClick={controller.retryReference}>다시 조회</button>
          </div>
        ) : null}
        {state.side === "BUY" && displayBuyable?.estimated ? <div className="ds-ob-note">계산한 수량 · 주문 가능 여부는 증권사에서 확인</div> : null}
        <div className="ds-ob-note" data-testid="desk-submit-reason" style={{ minHeight: "2.8em" }}>
          {consentReason ? <span data-testid="desk-live-consent">{consentReason}</span> : null}
          {shownReason && shownReason !== consentReason ? <div>{shownReason}</div> : null}
        </div>
        {state.buyableError ? <div className="ds-row"><span className="ds-ob-note">{orderUserReason(state.buyableError, true)}</span><button type="button" className="ds-btn ds-btn--sm ds-btn--utility" disabled={state.buyableLoading} onClick={controller.retryBuyable}>다시 조회</button></div> : null}
        {state.side === "SELL" && controller.quantityPending ? <div className="ds-ob-note">보유 수량 확인 중입니다. 마지막으로 확인한 수량까지만 매도할 수 있습니다.</div> : null}
        {controller.resultUnlockPending ? <DeskResultUnlockConfirmation controller={controller} /> : null}
        {controller.resultLocked ? <button type="button" className="ds-btn ds-btn--sm ds-btn--utility" disabled={controller.checkingOrders} onClick={() => void controller.checkOrders()}>{controller.checkingOrders ? "주문 내역 확인 중" : "주문 내역 확인"}</button> : null}
        {state.error && orderUserReason(state.error) !== shownReason ? <div className="ds-ob-note" style={{ color: "var(--ds-danger)", whiteSpace: "pre-line" }}>{orderUserReason(state.error)}</div> : null}
        {state.message ? <div className="ds-ob-note" style={{ color: "var(--ds-success)" }}>{state.message}</div> : null}
      </div>
      <div style={{ padding: "6px var(--ds-space-md)", flexShrink: 0 }}>
        <button className="ds-btn ds-btn--primary" type="button" disabled={Boolean(controller.submitDisabledReason) || state.submitting || state.buyableLoading} onClick={() => void controller.submit()} style={{ width: "100%" }}>
          {state.submitting ? "처리 중" : state.dryRun ? "주문 점검" : "주문 전송"}
        </button>
      </div>
    </div>
  );
}

function DeskResultUnlockConfirmation({ controller }: { controller: DeskOrderController }) {
  const description = "이 계좌는 주문 이력 조회를 지원하지 않습니다 · 증권사 앱에서 결과를 확인한 뒤 해제하세요";
  const label = "증권사에서 주문 결과를 확인했습니다";
  const close = () => controller.confirmResultUnlock(false);
  const confirm = () => controller.confirmResultUnlock(true);
  if (!controller.keyboardShortcutsEnabled) return <div className="ds-result-unlock">
    <style>{`.ds-result-unlock .ds-confirm-sheet-actions { grid-template-columns: minmax(0, 1fr); } .ds-result-unlock .ds-confirm-sheet-actions .ds-btn { white-space: normal; height: auto; }`}</style>
    <DsConfirmSheet open layerIndex={320} title="주문 결과 확인" description={description} confirmLabel={label} cancelLabel="돌아가기" onConfirm={confirm} onClose={close} />
  </div>;
  return <div className="ds-modal-backdrop" style={{ position: "fixed", inset: 0, zIndex: 320, background: "rgba(0,0,0,.55)", display: "grid", placeItems: "center" }} onClick={close}>
    <section className="ds-card ds-stack" role="dialog" aria-modal="true" aria-label="주문 결과 확인" style={{ width: "min(480px,90vw)", padding: 24, gap: 16 }} onClick={(event) => event.stopPropagation()}>
      <strong>주문 결과 확인</strong><p>{description}</p><div className="ds-stack"><button autoFocus type="button" className="ds-btn ds-btn--secondary" onClick={close}>돌아가기</button><button type="button" className="ds-btn ds-btn--primary" onClick={confirm}>{label}</button></div>
    </section>
  </div>;
}

/** Desktop has a structured modal; mobile reuses the existing sheet body. */
export function DeskOrderConfirmation({ controller }: { controller: DeskOrderController }) {
  const value = controller.state.confirmation;
  const desktopOpen = Boolean(value) && controller.keyboardShortcutsEnabled;
  const dialogRef = useFocusTrap<HTMLElement>(
    desktopOpen,
    () => controller.confirmOrder(false),
    undefined,
    { lockBodyScroll: true },
  );
  // The mobile confirmation is a stage of the existing ticket. A third history
  // marker closes the symbol parent when popped, so reuse the ticket's history.
  useEffect(() => {
    if (!value) return;
    const onBack = () => controller.confirmOrder(false);
    window.addEventListener("popstate", onBack);
    return () => { window.removeEventListener("popstate", onBack); };
  }, [value, controller]);
  if (!value) return null;
  const money = (amount: number) => new Intl.NumberFormat("ko-KR", { style: "currency", currency: controller.market === "kr" ? "KRW" : "USD" }).format(amount);
  const detailStyle = { margin: 0, textAlign: "right" as const, fontWeight: 600 };
  const content = <div className="ds-stack" style={{ gap: 12 }}>
    <strong>{value.name} · {value.code}</strong>
    {value.resolution.capability.basis === "rule_projected" ? <small>거래일·세션: 규정 기준</small> : null}
    <dl style={{ display: "grid", gridTemplateColumns: "1fr auto", gap: "10px 16px", margin: 0 }}><dt>매수/매도</dt><dd style={detailStyle}>{value.side === "BUY" ? "매수" : "매도"}</dd><dt>수량</dt><dd style={detailStyle}>{value.quantity.toLocaleString("ko-KR")}주</dd><dt>가격</dt><dd style={detailStyle}>{value.price ? money(value.price) : "시장가/종가"}</dd><dt>주문유형</dt><dd style={detailStyle}>{value.resolution.resolved_order_type_label || "주문유형 확인 필요"}</dd><dt>거래소</dt><dd style={detailStyle}>{value.resolution.resolved_venue || "확인 불가"}</dd><dt>예상 금액</dt><dd style={detailStyle}>{money(value.amount)}</dd></dl>
    <label><input type="checkbox" checked={controller.state.skipConfirmation} disabled={!value.allowSkip} onChange={(event) => controller.setSkipConfirmation(event.target.checked)} /> 오늘 다시 묻지 않음</label>
    <small>이 브라우저의 해당 시장에만 적용됩니다. 다른 기기·브라우저에는 적용되지 않습니다.</small>
  </div>;
  if (!controller.keyboardShortcutsEnabled) return <DsConfirmSheet open layerIndex={220} title={value.title} confirmLabel="확인 후 전송" cancelLabel="돌아가기" onConfirm={() => controller.confirmOrder(true)} onClose={() => controller.confirmOrder(false)}>{content}</DsConfirmSheet>;
  return <div className="ds-modal-backdrop" style={{ position: "fixed", inset: 0, zIndex: 300, background: "rgba(0,0,0,.55)", display: "grid", placeItems: "center" }} onClick={() => controller.confirmOrder(false)}>
    <section ref={dialogRef} tabIndex={-1} className="ds-card ds-stack" role="dialog" aria-modal="true" aria-label={value.title} style={{ width: "min(480px,90vw)", maxHeight: "90vh", overflow: "auto", padding: 24, gap: 16 }} onClick={(event) => event.stopPropagation()}>
      <strong>{value.title}</strong>{content}<div className="ds-row"><button autoFocus type="button" className="ds-btn ds-btn--secondary" onClick={() => controller.confirmOrder(false)}>돌아가기</button><button type="button" className="ds-btn ds-btn--primary" onClick={() => controller.confirmOrder(true)}>확인 후 전송</button></div>
    </section>
  </div>;
}
