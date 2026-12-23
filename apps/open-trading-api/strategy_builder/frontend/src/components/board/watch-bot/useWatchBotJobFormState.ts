"use client";

import { useCallback, useMemo, useReducer } from "react";
import type { StrategyInfo, StrategyTimeframe } from "@/types/signal";
import type {
  PositionLimitBasis,
  WatchBotBuySizingBasis,
  WatchBotEffectivePolicy,
  WatchBotJobConfig,
  WatchBotSellSizingBasis,
  WatchBotStock,
  UsDailySignalTiming,
} from "@/types/watch-bot";
import {
  isMinuteStrategyTimeframe,
  strategyTimeframeLabel,
} from "@/generated/frontend-shared/strategy/strategy-timeframes";
import { riskSourceLabel } from "@/lib/watch-bot/risk";
import { normalizeWatchBotStocksForEditor } from "@/lib/watch-bot-stocks";
import { MAX_WATCH_BOT_STOCKS_PER_JOB } from "@/lib/watch-bot/universe-import";
import { formatRoundedWon } from "@/lib/markets/shared/desk-format";
import {
  watchBotSessionBlockReason,
  type WatchBotMarket,
} from "@/lib/watch-bot/runtime-events";

export interface WatchBotJobFormStateValues {
  jobName: string;
  stocks: WatchBotStock[];
  intervalSeconds: number;
  /**
   * SPL-S8-UI: true = 「전략 기본값 따름」 — 진입 크기(basis·값·수량)를 함께
   * 보내지 않는다. false 면 아래 basis·값을 함께 확정값으로 보낸다.
   */
  buySizingFollowsStrategy: boolean;
  /**
   * SPL-S8-UI-F1: 저장본이 basis·값 중 하나만 가진 부분 지정(서버 S8-F2 가
   * 거부)이면 true. 값을 채우지 않고 사용자가 직접 정하거나 「전략 기본값
   * 따름」을 고를 때까지 저장을 막는다.
   */
  buySizingNeedsChoice: boolean;
  /** 고정 주수의 유일한 값(입력 칸·payload 공용). 비고정 basis 는 buySizingValue. */
  quantityPerTrade: number;
  buySizingBasis: WatchBotBuySizingBasis;
  buySizingValue: number;
  riskStopLossPct: number;
  sellSizingBasis: WatchBotSellSizingBasis;
  sellSizingValue: number;
  signalTimeframe: StrategyTimeframe;
  /** D513 — 미장 일봉 신호 시점. 국장 잡에는 영향이 없다. */
  usDailySignalTiming: UsDailySignalTiming;
  positionLimitBasis: PositionLimitBasis;
  positionLimitAmount: number;
  positionLimitRatioPct: number;
  dailyLossLimitPct: number;
  maxDrawdownLimitPct: number;
  consecutiveLossLimit: number;
  maxConcurrentPositions: number;
  minCashReservePct: number;
  volatilityTargetAnnualPct: number;
  volatilityLookbackBars: number;
  volatilityMaxScale: number;
  maxAccountGrossExposurePct: number;
  maxAccountNetExposurePct: number;
  maxSymbolExposurePct: number;
  maxSectorExposurePct: number;
  maxFactorExposurePct: number;
  maxPairCorrelation: number;
  correlationLookbackBars: number;
  riskClassificationsJson: string;
  rejectionRateLimitPct: number;
  rejectionWindowOrders: number;
  rejectionMinSamples: number;
  longTermThesis: string;
  longTermTargetPrice: number;
  longTermHorizonDate: string;
  longTermFundamentalMetric: string;
  longTermFundamentalBaseline: number;
  longTermMaxDeteriorationPct: number;
  expectedDividendYieldPct: number;
  dividendTaxRatePct: number;
  protectiveStopPrice: number;
  protectiveTakeProfitPrice: number;
  useBrokerStop: boolean;
  brokerStopSlippagePct: number | null;
  brokerStopTrailingRatchet: boolean;
  rebalanceCadence: "" | "weekly" | "monthly" | "quarterly";
  orderPriceType: "market" | "limit";
  limitSlippageCapPct: number;
  approvalMode: "manual" | "automatic";
  allowAutoProtectiveExit: boolean;
  limitTimeoutSeconds: number;
  maxCancelReplace: number;
  partialFillPolicy: "keep" | "cancel_remaining" | "replace_remaining";
  slicingMode: "" | "twap" | "participation";
  sliceCount: number;
  sliceIntervalSeconds: number;
  maxBookParticipationPct: number;
  venueRouting: "selected_session" | "fixed" | "best_explicit";
  fixedVenue: "" | "KRX" | "NXT";
  fallbackVenue: "" | "KRX" | "NXT";
  /** null = 미입력 → 서버가 실행 증권사·시장·종목별 공식 기본 요율 적용. */
  krxFeeBps: number | null;
  nxtFeeBps: number | null;
  entryAllowedAfterHhmm: string;
  entryAllowedBeforeHhmm: string;
  forceExitAtHhmm: string;
  /** SPL-S8-UI: null = 「전략 기본값 따름」(키 누락), true/false = 확정값. */
  allowOvernight: boolean | null;
  paperStartingCash: number;
  /** null = 미입력 → 공식 기본 요율(서버). 사용자가 넣은 값(0 포함)만 저장한다. */
  commissionRatePct: number | null;
  taxRatePct: number | null;
  /** null = 미입력 → 0(사용자 입력 때만 적용). */
  slippageRatePct: number | null;
  cooldownSeconds: number;
  autoSell: boolean;
  blockBuyOnVi: boolean;
  viBlockMigratedFromMarketHalt: boolean;
  marketSession: string;
}

interface UseWatchBotJobFormStateOptions {
  defaultPositionLimitBasis?: PositionLimitBasis;
  defaultPaperStartingCash?: number;
  /** 주문 안전: 워크스페이스(env) 전략 금액 한도 기본값. 양수만 강화로 적용된다. */
  defaultPositionLimitAmount?: number;
  /** 주문 안전: 워크스페이스(env) 총자산 비중 한도 기본값. 0~100 으로 정규화한다. */
  defaultPositionLimitRatioPct?: number;
  initialValues?: Partial<WatchBotJobFormStateValues>;
}

function parseDefaultNumber(rawValue: string | undefined, fallback: number) {
  if (rawValue == null || rawValue.trim() === "") {
    return fallback;
  }
  const parsed = Number(rawValue);
  if (!Number.isFinite(parsed)) {
    return fallback;
  }
  return parsed;
}

const MAX_POSITION_LIMIT_AMOUNT = Number.MAX_SAFE_INTEGER;

/**
 * 주문 안전 상한 기본값 — 워치봇 투자 상한은 낮추는(강화하는) 방향만 허용한다.
 * 음수·0·비유한 fallback 은 0(무제한)으로, 양수 fallback 은 소수점 버림·u64 범위로
 * 정규화한다. 값이 없거나 0 이면 기존과 같이 무제한(0)이다.
 */
function normalizePositionLimitAmountFallback(fallback: number): number {
  if (!Number.isFinite(fallback) || fallback <= 0) {
    return 0;
  }
  return Math.min(MAX_POSITION_LIMIT_AMOUNT, Math.floor(fallback));
}

function normalizePositionLimitAmount(
  value: number | undefined,
  fallback = 0,
): number {
  const normalizedFallback = normalizePositionLimitAmountFallback(fallback);
  if (value == null || !Number.isFinite(value) || value <= 0) {
    return normalizedFallback;
  }
  return Math.min(MAX_POSITION_LIMIT_AMOUNT, Math.floor(value));
}

/** 비율 fallback 은 0 이상 100 이하로 정규화한다(>100 이 무제한 0 으로 풀리지 않게). */
function normalizePositionLimitRatioPctFallback(fallback: number): number {
  if (!Number.isFinite(fallback) || fallback <= 0) {
    return 0;
  }
  return Math.min(100, fallback);
}

function normalizePositionLimitRatioPct(
  value: number | undefined,
  fallback = 0,
): number {
  const normalizedFallback = normalizePositionLimitRatioPctFallback(fallback);
  if (value == null || !Number.isFinite(value) || value <= 0) {
    return normalizedFallback;
  }
  return Math.min(100, value);
}

export function parseDefaultPositionLimitAmount(
  rawValue: string | undefined,
  fallback = 0,
): number {
  const normalizedFallback = normalizePositionLimitAmountFallback(fallback);
  if (rawValue == null || rawValue.trim() === "") {
    return normalizedFallback;
  }
  const parsed = Number(rawValue);
  if (!Number.isFinite(parsed) || parsed <= 0) {
    return normalizedFallback;
  }
  return Math.min(MAX_POSITION_LIMIT_AMOUNT, Math.floor(parsed));
}

export function parseDefaultPositionLimitRatioPct(
  rawValue: string | undefined,
  fallback = 0,
): number {
  const normalizedFallback = normalizePositionLimitRatioPctFallback(fallback);
  if (rawValue == null || rawValue.trim() === "") {
    return normalizedFallback;
  }
  const parsed = Number(rawValue);
  if (!Number.isFinite(parsed) || parsed <= 0) {
    return normalizedFallback;
  }
  return Math.min(100, parsed);
}

/**
 * 워크스페이스(env) 기본값. 폼 초기값과 검토 섹션 "설정 요약(기본값 대비)"
 * 기준선이 같은 값을 공유해야 env 로 기본을 바꾼 배포에서 미변경 항목이
 * '기본값과 다른 항목'으로 잘못 표기되지 않는다.
 */
export const WATCH_BOT_DEFAULT_POSITION_LIMIT_BASIS: PositionLimitBasis =
  process.env.NEXT_PUBLIC_WATCH_BOT_DEFAULT_LIMIT_BASIS === "purchase"
    ? "purchase"
    : "evaluation";
export const WATCH_BOT_DEFAULT_PAPER_STARTING_CASH = parseDefaultNumber(
  process.env.NEXT_PUBLIC_WATCH_BOT_DEFAULT_PAPER_CASH,
  100_000_000,
);
/**
 * WTS #10: docker-compose/Dockerfile 이 주입하는 워크스페이스 기본 투자 상한.
 * env 가 없거나 0 이면 무제한(0) — 양수면 새 잡 기본값을 해당 상한으로 낮춘다.
 */
export const WATCH_BOT_DEFAULT_POSITION_LIMIT_AMOUNT =
  parseDefaultPositionLimitAmount(
    process.env.NEXT_PUBLIC_WATCH_BOT_DEFAULT_LIMIT_AMOUNT,
    0,
  );
export const WATCH_BOT_DEFAULT_POSITION_LIMIT_RATIO_PCT =
  parseDefaultPositionLimitRatioPct(
    process.env.NEXT_PUBLIC_WATCH_BOT_DEFAULT_LIMIT_RATIO_PCT,
    0,
  );

type WatchBotJobFormPatch = Partial<WatchBotJobFormStateValues>;

type WatchBotJobFormAction =
  | { type: "patch"; patch: WatchBotJobFormPatch }
  | { type: "reset"; next: WatchBotJobFormStateValues };

export function buildInitialFormState({
  defaultPositionLimitBasis = WATCH_BOT_DEFAULT_POSITION_LIMIT_BASIS,
  defaultPaperStartingCash = WATCH_BOT_DEFAULT_PAPER_STARTING_CASH,
  defaultPositionLimitAmount = WATCH_BOT_DEFAULT_POSITION_LIMIT_AMOUNT,
  defaultPositionLimitRatioPct = WATCH_BOT_DEFAULT_POSITION_LIMIT_RATIO_PCT,
}: UseWatchBotJobFormStateOptions = {}): WatchBotJobFormStateValues {
  return {
    jobName: "",
    stocks: [],
    intervalSeconds: 300,
    // SPL-S8-UI: 새 작업은 진입 크기·오버나잇을 전략 기본값에 맡긴다(키 누락).
    // 아래 1주 값은 사용자가 직접 정하기로 바꿨을 때의 시작값일 뿐이다.
    buySizingFollowsStrategy: true,
    buySizingNeedsChoice: false,
    quantityPerTrade: 1,
    buySizingBasis: "fixed_quantity",
    buySizingValue: 1,
    riskStopLossPct: 0,
    sellSizingBasis: "full",
    sellSizingValue: 0,
    signalTimeframe: "1d",
    usDailySignalTiming: "after_settlement",
    positionLimitBasis: defaultPositionLimitBasis,
    // 주문 안전: env 기본 상한은 새 잡 초기값만 강화한다. 저장된 잡의 한도는
    // watchBotJobConfigToFormValues 가 그대로 복원한다(아래 주석 참고).
    positionLimitAmount: normalizePositionLimitAmount(
      defaultPositionLimitAmount,
    ),
    positionLimitRatioPct: normalizePositionLimitRatioPct(
      defaultPositionLimitRatioPct,
    ),
    // -----------------------------------------------------------------------
    // 안전 기본값 — 서킷브레이커 (신규 생성 폼 초기값에만 적용, 저장된 잡
    // config 는 절대 건드리지 않는다)
    // 전부 0(비활성)이면 전략 이상 동작 시 손실을 자동으로 멈출 장치가 없어
    // 초보 보호 차원에서 보수적인 값을 기본으로 켠다. 0 입력은 여전히
    // "비활성/무제한"으로 동작하므로(런타임 normalize: 양수만 유지 → None)
    // 사용자는 언제든 0으로 끌 수 있다.
    // 주의: 이 값은 검토 섹션 "설정 요약(기본값 대비)"과 shared/jobDefaults.ts
    // 파생 기준선이기도 하다. 서킷 0 으로 저장된 기존 잡을 수정 모드로 열면
    // 이제 "기본값과 다른 항목"에 서킷 off 가 노출된다 — 미설정 상태를
    // 사용자가 인지하도록 의도된 동작 변화다.
    // -----------------------------------------------------------------------
    dailyLossLimitPct: 3, // 일일 손실 3% 도달 시 신규 진입 차단
    maxDrawdownLimitPct: 10, // 자산 고점 대비 -10% 도달 시 신규 진입 차단
    consecutiveLossLimit: 5, // 5연속 손절 시 신규 진입 차단
    minCashReservePct: 0,
    maxConcurrentPositions: 10, // 동시 보유 최대 10종목(유니버스 폭주 방지)
    volatilityTargetAnnualPct: 0,
    volatilityLookbackBars: 20,
    volatilityMaxScale: 1,
    maxAccountGrossExposurePct: 0,
    maxAccountNetExposurePct: 0,
    maxSymbolExposurePct: 0,
    maxSectorExposurePct: 0,
    maxFactorExposurePct: 0,
    maxPairCorrelation: 0,
    correlationLookbackBars: 60,
    riskClassificationsJson: "{}",
    rejectionRateLimitPct: 0,
    rejectionWindowOrders: 50,
    rejectionMinSamples: 10,
    longTermThesis: "",
    longTermTargetPrice: 0,
    longTermHorizonDate: "",
    longTermFundamentalMetric: "",
    longTermFundamentalBaseline: 0,
    longTermMaxDeteriorationPct: 20,
    expectedDividendYieldPct: 0,
    dividendTaxRatePct: 0,
    protectiveStopPrice: 0,
    protectiveTakeProfitPrice: 0,
    useBrokerStop: false,
    brokerStopSlippagePct: null,
    brokerStopTrailingRatchet: false,
    rebalanceCadence: "",
    orderPriceType: "market",
    limitSlippageCapPct: 0.5,
    approvalMode: "manual",
    allowAutoProtectiveExit: false,
    limitTimeoutSeconds: 0,
    maxCancelReplace: 0,
    partialFillPolicy: "cancel_remaining",
    slicingMode: "",
    sliceCount: 2,
    sliceIntervalSeconds: 60,
    maxBookParticipationPct: 10,
    venueRouting: "selected_session",
    fixedVenue: "",
    fallbackVenue: "",
    krxFeeBps: null,
    nxtFeeBps: null,
    entryAllowedAfterHhmm: "",
    entryAllowedBeforeHhmm: "",
    forceExitAtHhmm: "",
    allowOvernight: null,
    paperStartingCash: defaultPaperStartingCash,
    // 체결 비용은 미입력(null)으로 시작한다. 서버가 실행 증권사·시장·거래소·
    // 종목(ETF/ETN 면제)별 공식 기본 요율(contracts/cost-pricing-defaults.json)을
    // 적용하고, 사용자가 입력한 값만 덮어쓴다. 슬리피지는 입력 때만 적용.
    commissionRatePct: null,
    taxRatePct: null,
    slippageRatePct: null,
    cooldownSeconds: 600,
    autoSell: true,
    blockBuyOnVi: false,
    viBlockMigratedFromMarketHalt: false,
    marketSession: "",
  };
}

/** 잔량 재주문을 고르면 최대 횟수는 1~3 이어야 한다(0 이면 1 로 맞춰 화면·저장값을 일치시킨다). */
export function applyWatchBotFormPatch(
  state: WatchBotJobFormStateValues,
  patch: WatchBotJobFormPatch,
): WatchBotJobFormStateValues {
  const next = { ...state, ...patch };
  if (next.partialFillPolicy === "replace_remaining" && !(next.maxCancelReplace >= 1)) {
    next.maxCancelReplace = 1;
  }
  return next;
}

function watchBotJobFormReducer(
  state: WatchBotJobFormStateValues,
  action: WatchBotJobFormAction,
): WatchBotJobFormStateValues {
  if (action.type === "reset") {
    return action.next;
  }
  return applyWatchBotFormPatch(state, action.patch);
}

export function useWatchBotJobFormState({
  defaultPositionLimitBasis = WATCH_BOT_DEFAULT_POSITION_LIMIT_BASIS,
  defaultPaperStartingCash = WATCH_BOT_DEFAULT_PAPER_STARTING_CASH,
  defaultPositionLimitAmount = WATCH_BOT_DEFAULT_POSITION_LIMIT_AMOUNT,
  defaultPositionLimitRatioPct = WATCH_BOT_DEFAULT_POSITION_LIMIT_RATIO_PCT,
  initialValues,
}: UseWatchBotJobFormStateOptions = {}) {
  const initialState = useMemo(
    () => ({
      ...buildInitialFormState({
        defaultPositionLimitBasis,
        defaultPaperStartingCash,
        defaultPositionLimitAmount,
        defaultPositionLimitRatioPct,
      }),
      ...initialValues,
    }),
    [
      defaultPaperStartingCash,
      defaultPositionLimitAmount,
      defaultPositionLimitBasis,
      defaultPositionLimitRatioPct,
      initialValues,
    ],
  );
  const [state, dispatch] = useReducer(watchBotJobFormReducer, initialState);

  const patchFormState = useCallback((patch: WatchBotJobFormPatch) => {
    dispatch({ type: "patch", patch });
  }, []);

  const resetFormState = useCallback(
    (overrides: WatchBotJobFormPatch = {}) => {
      dispatch({
        type: "reset",
        next: {
          ...buildInitialFormState({
            defaultPositionLimitBasis,
            defaultPaperStartingCash,
            defaultPositionLimitAmount,
            defaultPositionLimitRatioPct,
          }),
          ...initialValues,
          ...overrides,
        },
      });
    },
    [
      defaultPaperStartingCash,
      defaultPositionLimitAmount,
      defaultPositionLimitBasis,
      defaultPositionLimitRatioPct,
      initialValues,
    ],
  );

  const setters = useMemo(
    () => ({
      setJobName: (jobName: string) => patchFormState({ jobName }),
      setStocks: (stocks: WatchBotStock[]) => patchFormState({ stocks }),
      setIntervalSeconds: (intervalSeconds: number) =>
        patchFormState({ intervalSeconds }),
      setBuySizingFollowsStrategy: (buySizingFollowsStrategy: boolean) =>
        patchFormState({ buySizingFollowsStrategy, buySizingNeedsChoice: false }),
      setQuantityPerTrade: (quantityPerTrade: number) =>
        patchFormState({ quantityPerTrade, buySizingNeedsChoice: false }),
      setBuySizingBasis: (buySizingBasis: WatchBotBuySizingBasis) =>
        patchFormState({ buySizingBasis }),
      setBuySizingValue: (buySizingValue: number) =>
        patchFormState({ buySizingValue, buySizingNeedsChoice: false }),
      setRiskStopLossPct: (riskStopLossPct: number) =>
        patchFormState({ riskStopLossPct }),
      setSellSizingBasis: (sellSizingBasis: WatchBotSellSizingBasis) =>
        patchFormState({ sellSizingBasis }),
      setSellSizingValue: (sellSizingValue: number) =>
        patchFormState({ sellSizingValue }),
      setSignalTimeframe: (signalTimeframe: StrategyTimeframe) =>
        patchFormState({ signalTimeframe }),
      setUsDailySignalTiming: (usDailySignalTiming: UsDailySignalTiming) =>
        patchFormState({ usDailySignalTiming }),
      setPositionLimitBasis: (positionLimitBasis: PositionLimitBasis) =>
        patchFormState({ positionLimitBasis }),
      setPositionLimitAmount: (positionLimitAmount: number) =>
        patchFormState({ positionLimitAmount }),
      setPositionLimitRatioPct: (positionLimitRatioPct: number) =>
        patchFormState({ positionLimitRatioPct }),
      setDailyLossLimitPct: (dailyLossLimitPct: number) =>
        patchFormState({ dailyLossLimitPct }),
      setMaxDrawdownLimitPct: (maxDrawdownLimitPct: number) =>
        patchFormState({ maxDrawdownLimitPct }),
      setConsecutiveLossLimit: (consecutiveLossLimit: number) =>
        patchFormState({ consecutiveLossLimit }),
      setMaxConcurrentPositions: (maxConcurrentPositions: number) =>
        patchFormState({ maxConcurrentPositions }),
      setMinCashReservePct: (minCashReservePct: number) =>
        patchFormState({ minCashReservePct }),
      setVolatilityTargetAnnualPct: (volatilityTargetAnnualPct: number) =>
        patchFormState({ volatilityTargetAnnualPct }),
      setVolatilityLookbackBars: (volatilityLookbackBars: number) =>
        patchFormState({ volatilityLookbackBars }),
      setVolatilityMaxScale: (volatilityMaxScale: number) =>
        patchFormState({ volatilityMaxScale }),
      setMaxAccountGrossExposurePct: (maxAccountGrossExposurePct: number) =>
        patchFormState({ maxAccountGrossExposurePct }),
      setMaxAccountNetExposurePct: (maxAccountNetExposurePct: number) =>
        patchFormState({ maxAccountNetExposurePct }),
      setMaxSymbolExposurePct: (maxSymbolExposurePct: number) =>
        patchFormState({ maxSymbolExposurePct }),
      setMaxSectorExposurePct: (maxSectorExposurePct: number) =>
        patchFormState({ maxSectorExposurePct }),
      setMaxFactorExposurePct: (maxFactorExposurePct: number) =>
        patchFormState({ maxFactorExposurePct }),
      setMaxPairCorrelation: (maxPairCorrelation: number) =>
        patchFormState({ maxPairCorrelation }),
      setCorrelationLookbackBars: (correlationLookbackBars: number) =>
        patchFormState({ correlationLookbackBars }),
      setRiskClassificationsJson: (riskClassificationsJson: string) =>
        patchFormState({ riskClassificationsJson }),
      setRejectionRateLimitPct: (rejectionRateLimitPct: number) =>
        patchFormState({ rejectionRateLimitPct }),
      setRejectionWindowOrders: (rejectionWindowOrders: number) =>
        patchFormState({ rejectionWindowOrders }),
      setRejectionMinSamples: (rejectionMinSamples: number) =>
        patchFormState({ rejectionMinSamples }),
      setLongTermThesis: (longTermThesis: string) =>
        patchFormState({ longTermThesis }),
      setLongTermTargetPrice: (longTermTargetPrice: number) =>
        patchFormState({ longTermTargetPrice }),
      setLongTermHorizonDate: (longTermHorizonDate: string) =>
        patchFormState({ longTermHorizonDate }),
      setLongTermFundamentalMetric: (longTermFundamentalMetric: string) =>
        patchFormState({ longTermFundamentalMetric }),
      setLongTermFundamentalBaseline: (longTermFundamentalBaseline: number) =>
        patchFormState({ longTermFundamentalBaseline }),
      setLongTermMaxDeteriorationPct: (longTermMaxDeteriorationPct: number) =>
        patchFormState({ longTermMaxDeteriorationPct }),
      setExpectedDividendYieldPct: (expectedDividendYieldPct: number) =>
        patchFormState({ expectedDividendYieldPct }),
      setDividendTaxRatePct: (dividendTaxRatePct: number) =>
        patchFormState({ dividendTaxRatePct }),
      setProtectiveStopPrice: (protectiveStopPrice: number) =>
        patchFormState({ protectiveStopPrice }),
      setProtectiveTakeProfitPrice: (protectiveTakeProfitPrice: number) =>
        patchFormState({ protectiveTakeProfitPrice }),
      setUseBrokerStop: (useBrokerStop: boolean) =>
        patchFormState({ useBrokerStop }),
      setBrokerStopSlippagePct: (brokerStopSlippagePct: number | null) =>
        patchFormState({ brokerStopSlippagePct }),
      setBrokerStopTrailingRatchet: (brokerStopTrailingRatchet: boolean) =>
        patchFormState({ brokerStopTrailingRatchet }),
      setRebalanceCadence: (
        rebalanceCadence: "" | "weekly" | "monthly" | "quarterly",
      ) => patchFormState({ rebalanceCadence }),
      setOrderPriceType: (orderPriceType: "market" | "limit") =>
        patchFormState({ orderPriceType }),
      setLimitSlippageCapPct: (limitSlippageCapPct: number) =>
        patchFormState({ limitSlippageCapPct }),
      setApprovalMode: (approvalMode: "manual" | "automatic") =>
        patchFormState({ approvalMode }),
      setAllowAutoProtectiveExit: (allowAutoProtectiveExit: boolean) =>
        patchFormState({ allowAutoProtectiveExit }),
      setLimitTimeoutSeconds: (limitTimeoutSeconds: number) =>
        patchFormState({ limitTimeoutSeconds }),
      setMaxCancelReplace: (maxCancelReplace: number) =>
        patchFormState({ maxCancelReplace }),
      setPartialFillPolicy: (
        partialFillPolicy: "keep" | "cancel_remaining" | "replace_remaining",
      ) => patchFormState({ partialFillPolicy }),
      setSlicingMode: (slicingMode: "" | "twap" | "participation") =>
        patchFormState({ slicingMode }),
      setSliceCount: (sliceCount: number) => patchFormState({ sliceCount }),
      setSliceIntervalSeconds: (sliceIntervalSeconds: number) =>
        patchFormState({ sliceIntervalSeconds }),
      setMaxBookParticipationPct: (maxBookParticipationPct: number) =>
        patchFormState({ maxBookParticipationPct }),
      setVenueRouting: (
        venueRouting: "selected_session" | "fixed" | "best_explicit",
      ) => patchFormState({ venueRouting }),
      setFixedVenue: (fixedVenue: "" | "KRX" | "NXT") => patchFormState({ fixedVenue }),
      setFallbackVenue: (fallbackVenue: "" | "KRX" | "NXT") => patchFormState({ fallbackVenue }),
      setKrxFeeBps: (krxFeeBps: number | null) => patchFormState({ krxFeeBps }),
      setNxtFeeBps: (nxtFeeBps: number | null) => patchFormState({ nxtFeeBps }),
      setEntryAllowedAfterHhmm: (entryAllowedAfterHhmm: string) =>
        patchFormState({ entryAllowedAfterHhmm }),
      setEntryAllowedBeforeHhmm: (entryAllowedBeforeHhmm: string) =>
        patchFormState({ entryAllowedBeforeHhmm }),
      setForceExitAtHhmm: (forceExitAtHhmm: string) =>
        patchFormState({ forceExitAtHhmm }),
      setAllowOvernight: (allowOvernight: boolean | null) =>
        patchFormState({ allowOvernight }),
      setPaperStartingCash: (paperStartingCash: number) =>
        patchFormState({ paperStartingCash }),
      setCommissionRatePct: (commissionRatePct: number | null) =>
        patchFormState({ commissionRatePct }),
      setTaxRatePct: (taxRatePct: number | null) => patchFormState({ taxRatePct }),
      setSlippageRatePct: (slippageRatePct: number | null) =>
        patchFormState({ slippageRatePct }),
      setCooldownSeconds: (cooldownSeconds: number) =>
        patchFormState({ cooldownSeconds }),
      setAutoSell: (autoSell: boolean) => patchFormState({ autoSell }),
      setBlockBuyOnVi: (blockBuyOnVi: boolean) =>
        patchFormState({ blockBuyOnVi }),
      setMarketSession: (marketSession: string) =>
        patchFormState({ marketSession }),
    }),
    [patchFormState],
  );

  return useMemo(
    () => ({
      ...state,
      ...setters,
      patchFormState,
      resetFormState,
    }),
    [patchFormState, resetFormState, setters, state],
  );
}

// ---------------------------------------------------------------------------
// 순수 헬퍼 — 서버 config ↔ 폼 값 매핑 (잡 상세 hydration / 변경 diff 기준선 공용)
// ---------------------------------------------------------------------------

/**
 * SPL-S8-UI-F1: 저장된 진입 크기 → 폼 값. 저장본의 의미를 그대로 옮긴다.
 * - 세 키 모두 누락 → 「전략 기본값 따름」(누락 보존)
 * - quantity_per_trade 만 있거나 basis·값이 함께 있음 → 확정값. 고정 주수는
 *   서버 sizing.rs 와 같이 buy_sizing_value(1 이상) 우선, 아니면 수량 —
 *   입력 칸과 payload 가 같은 quantityPerTrade 를 쓰므로 7주가 1주로 바뀌지 않는다.
 * - basis·값 중 하나만 있음(서버 S8-F2 거부) → 채우지 않고 사용자 선택 요구.
 */
function storedBuySizingToFormValues(config: WatchBotJobConfig) {
  const quantity = config.quantity_per_trade;
  const basis = config.buy_sizing_basis;
  const value = config.buy_sizing_value;
  const fixed = !basis || basis === "fixed_quantity";
  const fixedQuantity =
    fixed && value != null && Number.isFinite(value) && value >= 1
      ? Math.round(value)
      : Math.max(1, quantity ?? 1);
  return {
    buySizingFollowsStrategy: quantity == null && basis == null && value == null,
    buySizingNeedsChoice: quantity == null && (basis == null) !== (value == null),
    quantityPerTrade: fixedQuantity,
    buySizingBasis: basis ?? "fixed_quantity",
    buySizingValue: fixed ? fixedQuantity : (value ?? 0),
  };
}

/**
 * 서버 WatchBotJobConfig → 폼 상태 값. 잡 상세의 폼 hydration 과
 * "검토·확인" 변경 diff의 기준선(baseline)이 같은 매핑을 공유한다.
 */
export function watchBotJobConfigToFormValues(
  config: WatchBotJobConfig,
): WatchBotJobFormStateValues {
  return {
    jobName: config.name,
    stocks: normalizeWatchBotStocksForEditor(config.stocks, {
      position_limit_amount: config.position_limit_amount,
      position_limit_ratio_pct: config.position_limit_ratio_pct,
    }),
    intervalSeconds: config.interval_seconds,
    ...storedBuySizingToFormValues(config),
    riskStopLossPct: config.risk_stop_loss_pct ?? 0,
    sellSizingBasis: config.sell_sizing_basis ?? "full",
    sellSizingValue: config.sell_sizing_value ?? 0,
    signalTimeframe: config.signal_timeframe,
    usDailySignalTiming:
      config.us_daily_signal_timing === "at_market_close"
        ? "at_market_close"
        : "after_settlement",
    positionLimitBasis: config.position_limit_basis as PositionLimitBasis,
    positionLimitAmount: config.position_limit_amount ?? 0,
    positionLimitRatioPct: config.position_limit_ratio_pct ?? 0,
    dailyLossLimitPct: config.daily_loss_limit_pct ?? 0,
    maxDrawdownLimitPct: config.max_drawdown_limit_pct ?? 0,
    consecutiveLossLimit: config.consecutive_loss_limit ?? 0,
    maxConcurrentPositions: config.max_concurrent_positions ?? 0,
    minCashReservePct: config.min_cash_reserve_pct ?? 0,
    volatilityTargetAnnualPct:
      config.risk_policy?.volatility_target_annual_pct ?? 0,
    volatilityLookbackBars:
      config.risk_policy?.volatility_lookback_bars ?? 20,
    volatilityMaxScale: config.risk_policy?.volatility_max_scale ?? 1,
    maxAccountGrossExposurePct:
      config.risk_policy?.max_account_gross_exposure_pct ?? 0,
    maxAccountNetExposurePct:
      config.risk_policy?.max_account_net_exposure_pct ?? 0,
    maxSymbolExposurePct:
      config.risk_policy?.max_symbol_exposure_pct ?? 0,
    maxSectorExposurePct:
      config.risk_policy?.max_sector_exposure_pct ?? 0,
    maxFactorExposurePct:
      config.risk_policy?.max_factor_exposure_pct ?? 0,
    maxPairCorrelation: config.risk_policy?.max_pair_correlation ?? 0,
    correlationLookbackBars:
      config.risk_policy?.correlation_lookback_bars ?? 60,
    riskClassificationsJson: JSON.stringify(
      config.risk_policy?.classifications ?? {},
      null,
      2,
    ),
    rejectionRateLimitPct:
      config.risk_policy?.rejection_rate_limit_pct ?? 0,
    rejectionWindowOrders:
      config.risk_policy?.rejection_window_orders ?? 50,
    rejectionMinSamples:
      config.risk_policy?.rejection_min_samples ?? 10,
    longTermThesis: config.risk_policy?.long_term_thesis ?? "",
    longTermTargetPrice: config.risk_policy?.long_term_target_price ?? 0,
    longTermHorizonDate: config.risk_policy?.long_term_horizon_date ?? "",
    longTermFundamentalMetric:
      config.risk_policy?.long_term_fundamental_metric ?? "",
    longTermFundamentalBaseline:
      config.risk_policy?.long_term_fundamental_baseline ?? 0,
    longTermMaxDeteriorationPct:
      config.risk_policy?.long_term_max_deterioration_pct ?? 20,
    expectedDividendYieldPct:
      config.risk_policy?.expected_dividend_yield_pct ?? 0,
    dividendTaxRatePct: config.risk_policy?.dividend_tax_rate_pct ?? 0,
    protectiveStopPrice: config.protective_stop_price ?? 0,
    protectiveTakeProfitPrice: config.protective_take_profit_price ?? 0,
    useBrokerStop: config.use_broker_stop ?? false,
    brokerStopSlippagePct: config.broker_stop_slippage_pct ?? null,
    brokerStopTrailingRatchet: config.broker_stop_trailing_ratchet ?? false,
    rebalanceCadence: config.rebalance_cadence ?? "",
    orderPriceType: config.order_price_type === "limit" ? "limit" : "market",
    limitSlippageCapPct: config.limit_slippage_cap_pct ?? 0.5,
    approvalMode: config.approval_mode ?? "manual",
    allowAutoProtectiveExit: config.allow_auto_protective_exit ?? false,
    limitTimeoutSeconds: config.execution_policy?.limit_timeout_seconds ?? 0,
    maxCancelReplace: config.execution_policy?.max_cancel_replace ?? 0,
    partialFillPolicy:
      config.execution_policy?.partial_fill_policy ?? "cancel_remaining",
    slicingMode: config.execution_policy?.slicing_mode ?? "",
    sliceCount: config.execution_policy?.slice_count ?? 2,
    sliceIntervalSeconds:
      config.execution_policy?.slice_interval_seconds ?? 60,
    maxBookParticipationPct:
      config.execution_policy?.max_book_participation_pct ?? 10,
    venueRouting:
      config.execution_policy?.venue_routing ?? "selected_session",
    fixedVenue: config.execution_policy?.fixed_venue ?? "",
    fallbackVenue: config.execution_policy?.fallback_venue ?? "",
    krxFeeBps: config.execution_policy?.krx_fee_bps ?? null,
    nxtFeeBps: config.execution_policy?.nxt_fee_bps ?? null,
    entryAllowedAfterHhmm: config.entry_allowed_after_hhmm || "",
    entryAllowedBeforeHhmm: config.entry_allowed_before_hhmm || "",
    forceExitAtHhmm: config.force_exit_at_hhmm || "",
    allowOvernight: config.allow_overnight ?? null,
    paperStartingCash: config.paper_starting_cash || 100_000_000,
    commissionRatePct: config.commission_rate_pct ?? null,
    taxRatePct: config.tax_rate_pct ?? null,
    slippageRatePct: config.slippage_rate_pct ?? null,
    cooldownSeconds: config.cooldown_seconds,
    autoSell: config.auto_sell,
    blockBuyOnVi: Boolean(config.block_buy_on_vi),
    viBlockMigratedFromMarketHalt: config.vi_block_migrated_from_market_halt === true,
    marketSession: config.market_session || "",
  };
}

// ---------------------------------------------------------------------------
// 순수 검증 — §4-6 상호의존 검증 3종 + HH:MM 형식 (폼/테스트 공용)
// ---------------------------------------------------------------------------

export type WatchBotJobFormErrorField =
  | "jobName"
  | "strategy"
  | "stocks"
  | "marketSession"
  | "buySizingValue"
  | "riskStopLossPct"
  | "sellSizingValue"
  | "forceExitAtHhmm"
  | "entryAllowedAfterHhmm"
  | "entryAllowedBeforeHhmm"
  | "entryWindow"
  | "riskClassificationsJson"
  | "maxPairCorrelation"
  | "minCashReservePct"
  | "rejectionWindowOrders";

export type WatchBotJobFormFieldErrors = Partial<
  Record<WatchBotJobFormErrorField, string>
>;

const HHMM_PATTERN = /^([01]\d|2[0-3]):[0-5]\d$/;

export function isValidHhmm(value: string): boolean {
  return HHMM_PATTERN.test(value);
}

export interface WatchBotJobFormValidationInput {
  /** 작업 이름 — 이름 필드가 없는 폼(showJobName=false)은 undefined 로 검증 생략 */
  jobName?: string;
  hasStrategy: boolean;
  stockCount: number;
  market: WatchBotMarket;
  marketSession: string;
  /** SPL-S8-UI: true 면 진입 크기를 보내지 않으므로 크기 검증을 하지 않는다. */
  buySizingFollowsStrategy?: boolean;
  /** SPL-S8-UI-F1: 저장된 부분 지정 — 사용자가 고르기 전까지 저장 차단. */
  buySizingNeedsChoice?: boolean;
  buySizingBasis: WatchBotBuySizingBasis;
  buySizingValue: number;
  riskStopLossPct: number;
  sellSizingBasis: WatchBotSellSizingBasis;
  sellSizingValue: number;
  allowOvernight: boolean | null;
  forceExitAtHhmm: string;
  entryAllowedAfterHhmm: string;
  entryAllowedBeforeHhmm: string;
  maxSectorExposurePct?: number;
  maxFactorExposurePct?: number;
  riskClassificationsJson?: string;
  maxPairCorrelation?: number;
  minCashReservePct?: number;
  rejectionRateLimitPct?: number;
  rejectionWindowOrders?: number;
  rejectionMinSamples?: number;
}

const HHMM_FORMAT_MESSAGE = "HH:MM 형식(예: 09:05)으로 입력해주세요.";

/**
 * 제출 전 클라이언트 검증. 반환된 필드 오류가 하나라도 있으면 제출을 차단한다.
 * (a) risk_per_trade_pct 사이징 ↔ 손절 거리·리스크% 필수(0이면 주수 환산 불가)
 * (b) 오버나잇 금지 ↔ 강제 청산 시각: 화면은 요구하지 않는다(빈 칸은 YAML 상속, 유효 시각 판정은 서버 N1)
 * (c) HH:MM 형식 + 진입 허용 시작 <= 마감 순서(서버와 같이 끝점 포함, 시작=마감 허용)
 * 부가: 작업 이름 필수(페이지 배너가 모달에 가려지는 문제를 스텝 배지로 대체),
 *       SELL 고정 주수 0 차단(0주 청산은 무의미).
 */
export function validateWatchBotJobForm(
  input: WatchBotJobFormValidationInput,
): WatchBotJobFormFieldErrors {
  const errors: WatchBotJobFormFieldErrors = {};
  if (typeof input.jobName === "string" && !input.jobName.trim()) {
    errors.jobName = "작업 이름을 입력해주세요.";
  }
  if (!input.hasStrategy) {
    errors.strategy = "전략을 선택해주세요.";
  }
  if (input.stockCount <= 0) {
    errors.stocks = "감시 종목을 1개 이상 추가해주세요.";
  } else if (input.stockCount > MAX_WATCH_BOT_STOCKS_PER_JOB) {
    errors.stocks = `작업당 최대 ${MAX_WATCH_BOT_STOCKS_PER_JOB}종목까지 넣을 수 있습니다. 현재 ${input.stockCount}종목이라 저장할 수 없습니다. ${input.stockCount - MAX_WATCH_BOT_STOCKS_PER_JOB}종목을 줄여 주세요.`;
  }
  const sessionBlockReason = watchBotSessionBlockReason(
    input.market,
    input.marketSession,
  );
  if (sessionBlockReason) {
    errors.marketSession = sessionBlockReason;
  }
  if (input.buySizingNeedsChoice && !input.buySizingFollowsStrategy) {
    errors.buySizingValue =
      "저장된 매수 크기가 방식·값 중 하나만 있어 서버가 거부합니다. 값을 직접 정하거나 「전략 기본값 따름」을 골라주세요.";
  } else if (
    !input.buySizingFollowsStrategy &&
    input.buySizingBasis === "risk_per_trade_pct"
  ) {
    if (!(input.buySizingValue > 0)) {
      errors.buySizingValue =
        "한 번에 감수할 손실(%)이 0보다 커야 살 주수를 계산할 수 있습니다.";
    }
    if (!(input.riskStopLossPct > 0)) {
      errors.riskStopLossPct =
        "손절까지 몇 % 떨어질지가 0보다 커야 살 주수를 계산할 수 있습니다.";
    }
  }
  if (
    input.sellSizingBasis === "fixed_quantity" &&
    !(input.sellSizingValue > 0)
  ) {
    errors.sellSizingValue =
      "몇 주씩 팔지는 0보다 커야 합니다. 전부 팔 거면 '가진 것 전부'를 선택해주세요.";
  }
  const after = input.entryAllowedAfterHhmm.trim();
  const before = input.entryAllowedBeforeHhmm.trim();
  const forceExit = input.forceExitAtHhmm.trim();
  if (after && !isValidHhmm(after)) {
    errors.entryAllowedAfterHhmm = HHMM_FORMAT_MESSAGE;
  }
  if (before && !isValidHhmm(before)) {
    errors.entryAllowedBeforeHhmm = HHMM_FORMAT_MESSAGE;
  }
  // SPL-S8-UI-F1(B3): 오버나잇 금지 확정 + 빈 강제 청산 칸은 전략 YAML 시각을
  // 상속할 수 있다. 유효 시각이 없을 때의 거부는 서버(N1)가 한다.
  if (forceExit && !isValidHhmm(forceExit)) {
    errors.forceExitAtHhmm = HHMM_FORMAT_MESSAGE;
  }
  if (
    after &&
    before &&
    isValidHhmm(after) &&
    isValidHhmm(before) &&
    after > before
  ) {
    errors.entryWindow = "신규 진입 허용 시작이 마감보다 늦을 수 없습니다.";
  }
  if (
    input.maxPairCorrelation != null &&
    input.maxPairCorrelation !== 0 &&
    !(input.maxPairCorrelation > 0 && input.maxPairCorrelation < 1)
  ) {
    errors.maxPairCorrelation = "상관 상한은 0(비활성) 또는 0보다 크고 1보다 작아야 합니다.";
  }
  if (
    input.minCashReservePct != null &&
    !(Number.isFinite(input.minCashReservePct) &&
      input.minCashReservePct >= 0 &&
      input.minCashReservePct < 100)
  ) {
    errors.minCashReservePct =
      "최소 현금 유보 비율은 0 이상 100 미만이어야 합니다(0이면 미사용).";
  }
  if ((input.rejectionRateLimitPct ?? 0) > 0) {
    if (
      !(input.rejectionWindowOrders && input.rejectionWindowOrders >= 2) ||
      !(input.rejectionMinSamples && input.rejectionMinSamples >= 1) ||
      input.rejectionMinSamples > input.rejectionWindowOrders
    ) {
      errors.rejectionWindowOrders =
        "거부율 최소 표본은 1 이상이고 최근 표본 수 이하여야 합니다.";
    }
  }
  if ((input.maxSectorExposurePct ?? 0) > 0 || (input.maxFactorExposurePct ?? 0) > 0) {
    try {
      const parsed = JSON.parse(input.riskClassificationsJson?.trim() || "{}");
      if (!parsed || Array.isArray(parsed) || typeof parsed !== "object" || Object.keys(parsed).length === 0) {
        errors.riskClassificationsJson =
          "업종·요인별 한도를 사용하려면 종목별 분류와 출처를 입력하세요.";
      }
    } catch {
      errors.riskClassificationsJson = "종목별 분류 입력 형식을 확인해주세요.";
    }
  }
  return errors;
}

// ---------------------------------------------------------------------------
// 순수 안전 점검 — "검토·확인" 섹션 비차단 경고 (폼/테스트 공용)
// ---------------------------------------------------------------------------

export interface WatchBotJobSafetyWarning {
  key: string;
  message: string;
}

export interface WatchBotJobSafetyContext {
  /** dry-run 워크스페이스 여부 — 체결 비용 0% 낙관 왜곡 경고는 dry-run 에만 의미 */
  dryRun: boolean;
}

/**
 * 제출을 차단하지 않는 안전 경고(초보 보호). validateWatchBotJobForm 과 달리
 * "저장은 되지만 위험한 조합"을 검토 단계에서 알려준다. 스텝 ⑥ 배지에는
 * 반영하지 않는다(배지는 차단 검증 오류 전용).
 */
export function collectWatchBotJobSafetyWarnings(
  values: WatchBotJobFormStateValues,
  ctx: WatchBotJobSafetyContext,
): WatchBotJobSafetyWarning[] {
  const warnings: WatchBotJobSafetyWarning[] = [];
  const circuitAllOff =
    !(values.dailyLossLimitPct > 0) &&
    !(values.maxDrawdownLimitPct > 0) &&
    !(values.consecutiveLossLimit > 0) &&
    !(values.maxConcurrentPositions > 0) &&
    !(values.minCashReservePct > 0);
  if (circuitAllOff) {
    warnings.push({
      key: "circuitBreakersAllOff",
      message:
        "포트폴리오 서킷브레이커가 모두 꺼져 있습니다. 전략 이상 동작 시 손실을 자동으로 멈출 장치가 없습니다.",
    });
  }
  if (
    ctx.dryRun &&
    values.commissionRatePct === 0 &&
    values.taxRatePct === 0 &&
    !((values.slippageRatePct ?? 0) > 0)
  ) {
    warnings.push({
      key: "zeroExecutionCosts",
      message:
        "체결 비용이 0%로 설정되어 모의 수익률에 비용이 반영되지 않습니다.",
    });
  }
  if (
    isMinuteStrategyTimeframe(values.signalTimeframe) &&
    values.allowOvernight === true &&
    !values.forceExitAtHhmm.trim()
  ) {
    warnings.push({
      key: "minuteOvernightNoForceExit",
      message:
        "분봉 전략인데 오버나잇 보유가 허용되어 있고 강제 청산 시각도 없습니다. 다음날 갭 리스크에 노출됩니다.",
    });
  }
  return warnings;
}

// ---------------------------------------------------------------------------
// 순수 비교 — "검토·확인" 섹션의 설정 요약(기본값 대비)·변경 diff(원본 config 대비)
// ---------------------------------------------------------------------------

export interface WatchBotJobFormFieldDiff {
  key: string;
  label: string;
  before: string;
  after: string;
}

const formatWon = formatRoundedWon;
const formatPctValue = (value: number) =>
  `${value.toLocaleString("ko-KR", { maximumFractionDigits: 3 })}%`;
const zeroAs = (
  value: number,
  format: (v: number) => string,
  offLabel: string,
) => (value > 0 ? format(value) : offLabel);

const FOLLOW_STRATEGY_LABEL = "전략 기본값 따름";
const OFFICIAL_RATE_LABEL = "기본 요율";
const optionalPct = (value: number | null, emptyLabel: string) =>
  value === null ? emptyLabel : formatPctValue(value);

function formatBuySizingValue(v: WatchBotJobFormStateValues): string {
  if (v.buySizingFollowsStrategy) {
    return FOLLOW_STRATEGY_LABEL;
  }
  if (v.buySizingNeedsChoice) {
    return "일부만 지정(선택 필요)";
  }
  if (v.buySizingBasis === "available_cash_pct") {
    return `예수금 ${formatPctValue(v.buySizingValue)}`;
  }
  if (v.buySizingBasis === "risk_per_trade_pct") {
    return `리스크 ${formatPctValue(v.buySizingValue)}/트레이드`;
  }
  return `고정 ${v.quantityPerTrade.toLocaleString("ko-KR")}주`;
}

function formatSellSizingValue(v: WatchBotJobFormStateValues): string {
  if (v.sellSizingBasis === "fixed_quantity") {
    return `고정 ${v.sellSizingValue.toLocaleString("ko-KR")}주`;
  }
  if (v.sellSizingBasis === "holding_pct") {
    return `보유 ${formatPctValue(v.sellSizingValue)}`;
  }
  return "전량";
}

function formatRebalanceCadenceValue(v: WatchBotJobFormStateValues): string {
  if (v.rebalanceCadence === "weekly") return "주간";
  if (v.rebalanceCadence === "monthly") return "월간";
  if (v.rebalanceCadence === "quarterly") return "분기";
  return "연속(매 사이클)";
}

function stocksSignature(v: WatchBotJobFormStateValues): string {
  return v.stocks
    .map(
      (stock) =>
        `${stock.code}:${stock.position_limit_amount ?? ""}:${stock.position_limit_ratio_pct ?? ""}`,
    )
    .sort()
    .join("|");
}

function formatStocksValue(v: WatchBotJobFormStateValues): string {
  const limitCount = v.stocks.filter(
    (stock) =>
      (stock.position_limit_amount ?? 0) > 0 ||
      (stock.position_limit_ratio_pct ?? 0) > 0,
  ).length;
  const base = `${v.stocks.length}개`;
  return limitCount > 0 ? `${base} (한도 지정 ${limitCount})` : base;
}

interface WatchBotJobFormFieldDescriptor {
  key: string;
  label: string;
  format: (v: WatchBotJobFormStateValues) => string;
  /** format 문자열이 같아도 실제 구성이 다른 경우를 잡는 동등성 시그니처 */
  signature?: (v: WatchBotJobFormStateValues) => string;
}

const WATCH_BOT_JOB_FORM_FIELD_DESCRIPTORS: WatchBotJobFormFieldDescriptor[] = [
  {
    key: "jobName",
    label: "작업 이름",
    format: (v) => v.jobName.trim() || "(미입력)",
  },
  {
    key: "stocks",
    label: "감시 종목",
    format: formatStocksValue,
    signature: stocksSignature,
  },
  {
    key: "signalTimeframe",
    label: "전략 캔들 기준",
    format: (v) => strategyTimeframeLabel(v.signalTimeframe),
  },
  {
    key: "usDailySignalTiming",
    label: "미장 일봉 신호 시점",
    format: (v) =>
      v.usDailySignalTiming === "at_market_close"
        ? "장 마감 즉시 신호"
        : "정산 뒤 신호 (권장)",
  },
  {
    key: "intervalSeconds",
    label: "감시 주기",
    format: (v) => `${v.intervalSeconds.toLocaleString("ko-KR")}초`,
  },
  {
    key: "cooldownSeconds",
    label: "중복 신호 쿨다운",
    format: (v) => `${v.cooldownSeconds.toLocaleString("ko-KR")}초`,
  },
  { key: "buySizing", label: "한 번에 살 양", format: formatBuySizingValue },
  {
    key: "riskStopLossPct",
    label: "손절까지 볼 하락폭",
    format: (v) =>
      !v.buySizingFollowsStrategy && v.buySizingBasis === "risk_per_trade_pct"
        ? formatPctValue(v.riskStopLossPct)
        : "미사용",
  },
  { key: "sellSizing", label: "팔 때 파는 양", format: formatSellSizingValue },
  {
    key: "positionLimitBasis",
    label: "한도 기준",
    format: (v) =>
      v.positionLimitBasis === "purchase" ? "매입금액" : "평가금액",
  },
  {
    key: "positionLimitAmount",
    label: "전략 금액 한도",
    format: (v) => zeroAs(v.positionLimitAmount, formatWon, "무제한"),
  },
  {
    key: "positionLimitRatioPct",
    label: "총자산 비중 한도",
    format: (v) => zeroAs(v.positionLimitRatioPct, formatPctValue, "무제한"),
  },
  {
    key: "maxConcurrentPositions",
    label: "동시 보유 종목 수",
    format: (v) => zeroAs(v.maxConcurrentPositions, (n) => `${n}개`, "무제한"),
  },
  {
    key: "minCashReservePct",
    label: "최소 현금 유보",
    format: (v) => zeroAs(v.minCashReservePct, formatPctValue, "off"),
  },
  {
    key: "dailyLossLimitPct",
    label: "일일 손실 한도",
    format: (v) => zeroAs(v.dailyLossLimitPct, formatPctValue, "off"),
  },
  {
    key: "maxDrawdownLimitPct",
    label: "드로다운 한도",
    format: (v) => zeroAs(v.maxDrawdownLimitPct, formatPctValue, "off"),
  },
  {
    key: "consecutiveLossLimit",
    label: "연속 손실 한도",
    format: (v) => zeroAs(v.consecutiveLossLimit, (n) => `${n}회`, "off"),
  },
  {
    key: "protectiveStopPrice",
    label: "보호 손절가",
    format: (v) => zeroAs(v.protectiveStopPrice, formatWon, "off"),
  },
  {
    key: "protectiveTakeProfitPrice",
    label: "보호 익절가",
    format: (v) => zeroAs(v.protectiveTakeProfitPrice, formatWon, "off"),
  },
  {
    key: "useBrokerStop",
    label: "브로커 잔류 스톱",
    format: (v) => (v.useBrokerStop ? "사용" : "미사용"),
  },
  {
    key: "brokerStopSlippagePct",
    label: "증권사 손절 슬리피지 여유",
    format: (v) => (v.brokerStopSlippagePct ? `${v.brokerStopSlippagePct}%` : "0%"),
  },
  {
    key: "brokerStopTrailingRatchet",
    label: "증권사 추적 상향 갱신",
    format: (v) => (v.brokerStopTrailingRatchet ? "사용" : "미사용"),
  },
  {
    key: "rebalanceCadence",
    label: "리밸런싱 주기",
    format: formatRebalanceCadenceValue,
  },
  {
    key: "orderPriceType",
    label: "주문 가격",
    format: (v) =>
      v.orderPriceType === "limit"
        ? `지정가 (슬리피지 캡 ${formatPctValue(v.limitSlippageCapPct)})`
        : "시장가",
  },
  {
    key: "allowOvernight",
    label: "오버나잇",
    format: (v) =>
      v.allowOvernight == null
        ? FOLLOW_STRATEGY_LABEL
        : v.allowOvernight
          ? "허용"
          : "금지",
  },
  {
    key: "entryWindow",
    label: "신규 진입 허용",
    format: (v) =>
      v.entryAllowedAfterHhmm || v.entryAllowedBeforeHhmm
        ? `${v.entryAllowedAfterHhmm || "--:--"} ~ ${v.entryAllowedBeforeHhmm || "--:--"}`
        : FOLLOW_STRATEGY_LABEL,
  },
  {
    key: "forceExitAtHhmm",
    label: "강제 청산 시각",
    format: (v) =>
      v.allowOvernight === true
        ? "미사용"
        : v.forceExitAtHhmm || FOLLOW_STRATEGY_LABEL,
  },
  {
    key: "paperStartingCash",
    label: "가상 시작 자금",
    format: (v) => formatWon(v.paperStartingCash),
  },
  {
    key: "commissionRatePct",
    label: "수수료",
    format: (v) => optionalPct(v.commissionRatePct, OFFICIAL_RATE_LABEL),
  },
  {
    key: "taxRatePct",
    label: "거래세",
    format: (v) => optionalPct(v.taxRatePct, OFFICIAL_RATE_LABEL),
  },
  {
    key: "slippageRatePct",
    label: "슬리피지",
    format: (v) => optionalPct(v.slippageRatePct, "0%"),
  },
  {
    key: "autoSell",
    label: "SELL 자동 청산",
    format: (v) => (v.autoSell ? "허용" : "차단"),
  },
  {
    key: "blockBuyOnVi",
    label: "VI 때 매수 막기",
    format: (v) => (v.blockBuyOnVi ? "켜짐" : "꺼짐"),
  },
];

/**
 * reference 대비 달라진 필드만 라벨·이전→이후 문자열로 반환.
 * - 설정 요약: reference = buildInitialFormState() 기본값
 * - 변경 diff: reference = watchBotJobConfigToFormValues(원본 config)
 */
export function compareWatchBotJobFormValues(
  reference: WatchBotJobFormStateValues,
  current: WatchBotJobFormStateValues,
): WatchBotJobFormFieldDiff[] {
  const out: WatchBotJobFormFieldDiff[] = [];
  for (const descriptor of WATCH_BOT_JOB_FORM_FIELD_DESCRIPTORS) {
    const before = descriptor.format(reference);
    let after = descriptor.format(current);
    const changed = descriptor.signature
      ? descriptor.signature(reference) !== descriptor.signature(current)
      : before !== after;
    if (!changed) {
      continue;
    }
    if (before === after) {
      after = `${after} (구성 변경)`;
    }
    out.push({ key: descriptor.key, label: descriptor.label, before, after });
  }
  return out;
}

// ---------------------------------------------------------------------------
// 순수 비교 — 전략 선택·전략 파라미터 변경 diff (폼 상태 값 밖의 저장 대상)
// ---------------------------------------------------------------------------

export interface WatchBotStrategyDiffInput {
  baselineStrategyId: string | null;
  baselineStrategyName: string | null;
  baselineParams: Record<string, unknown> | null;
  currentStrategyId: string | null;
  currentStrategyName: string | null;
  currentParams: Record<string, unknown>;
}

/** 잡 상세 hydration(normalizeJobNumericParams)과 같은 기준 — 유한 숫자 값만 비교한다. */
function numericParamsOf(
  params: Record<string, unknown> | null | undefined,
): Record<string, number> {
  const out: Record<string, number> = {};
  for (const [key, value] of Object.entries(params ?? {})) {
    if (typeof value === "number" && Number.isFinite(value)) {
      out[key] = value;
    }
  }
  return out;
}

/**
 * strategy_id/params 는 WatchBotJobFormStateValues 밖에 있지만 저장 시 함께
 * 영속되므로, "저장 전 변경 diff"가 전략 교체·파라미터 변경을 놓치면
 * '저장할 변경 사항이 없습니다'가 거짓 표시된다. 전략이 바뀌면 파라미터
 * 공간 자체가 달라지므로 전략 행만 반환한다.
 */
export function buildWatchBotStrategyDiffEntries(
  input: WatchBotStrategyDiffInput,
): WatchBotJobFormFieldDiff[] {
  const strategyChanged =
    (input.currentStrategyId ?? null) !== (input.baselineStrategyId ?? null);
  if (strategyChanged) {
    return [
      {
        key: "strategy",
        label: "전략",
        before:
          input.baselineStrategyName || input.baselineStrategyId || "(없음)",
        after:
          input.currentStrategyName || input.currentStrategyId || "(미선택)",
      },
    ];
  }
  const before = numericParamsOf(input.baselineParams);
  const after = numericParamsOf(input.currentParams);
  const keys = [
    ...new Set([...Object.keys(before), ...Object.keys(after)]),
  ].sort();
  const changedKeys = keys.filter((key) => before[key] !== after[key]);
  if (changedKeys.length === 0) {
    return [];
  }
  const shownKeys = changedKeys.slice(0, 4);
  const overflow =
    changedKeys.length > shownKeys.length
      ? ` 외 ${changedKeys.length - shownKeys.length}건`
      : "";
  const formatSide = (side: Record<string, number>) =>
    shownKeys
      .map((key) => `${key}=${side[key] != null ? side[key] : "—"}`)
      .join(", ") + overflow;
  return [
    {
      key: "strategyParams",
      label: "전략 파라미터",
      before: formatSide(before),
      after: formatSide(after),
    },
  ];
}

// ---------------------------------------------------------------------------
// SPL-S8-UI: 서버 유효 정책(effective_policy_view) 표시 문구 — 값·출처를 그대로
// 옮겨 적기만 한다. 우선순위·기본값 규칙은 서버(effective_policy::resolve)가 정한다.
// ---------------------------------------------------------------------------

const EFFECTIVE_SOURCE_LABELS: Record<string, string> = {
  request: "작업",
  request_overlay: "작업",
  request_partial: "작업(일부만 지정)",
  risk: "전략 YAML risk",
  watch_bot: "전략 YAML watch_bot",
  position_sizing: "전략 YAML position_sizing",
  default: "없음(서버 기본값)",
};

export function watchBotEffectiveSourceLabel(source: string | undefined): string {
  if (!source) return "없음";
  return EFFECTIVE_SOURCE_LABELS[source] ?? source;
}

function formatEffectiveSizing(
  basis: string | null | undefined,
  value: number | null | undefined,
  atr?: { period?: number | null; multiplier?: number | null },
): string {
  if (!basis || value == null) return "미확정";
  if (basis === "atr_risk" && atr?.period != null && atr.multiplier != null) {
    const v = value.toLocaleString("ko-KR", { maximumFractionDigits: 3 });
    return `ATR 위험 ${v}% (기간 ${atr.period}, 배수 ${atr.multiplier}x)`;
  }
  const n = value.toLocaleString("ko-KR", { maximumFractionDigits: 3 });
  switch (basis) {
    case "fixed_quantity":
      return `${n}주`;
    case "available_cash_pct":
      return `예수금 ${n}%`;
    case "risk_per_trade_pct":
      return `리스크 ${n}%/트레이드`;
    case "equity_pct":
      return `총자산 ${n}%`;
    case "fixed_cash":
      return `고정 금액 ${n}`;
    case "atr_risk":
      return `ATR 위험 ${n}%`;
    default:
      return `${basis} ${n}`;
  }
}

const EQUITY_PCT_STOP_BASES = new Set(["equity_pct", "capital_pct", "account_pct"]);

/** 전략의 손절 기준: 서버 투영 기본값 → 로컬 빌더 상태(켜진 손절만) 순. */
export function watchBotStrategyStopLossBasis(
  strategy: StrategyInfo | null | undefined,
): string | undefined {
  const projected = strategy?.risk_defaults?.stop_loss_basis;
  if (projected) return projected;
  const stop = strategy?.builder_state?.risk?.stopLoss;
  return stop?.enabled ? stop.basis : undefined;
}

export function isWatchBotEquityPctStopBasis(basis: string | null | undefined): boolean {
  return EQUITY_PCT_STOP_BASES.has((basis ?? "").trim().toLowerCase());
}

/**
 * 총자본 대비(equity_pct) 손절 전략의 계좌 총자산 안내 문구. 해당 없으면 null.
 * 기존 잡에서 선택 전략이 저장된 전략과 같을 때만 서버 유효 정책을 우선하고,
 * 전략을 바꿨거나 신규 생성이면 선택한 전략의 손절 기준을 쓴다.
 */
export function describeWatchBotEquityPctStopNotice(input: {
  policyBasis?: string | null;
  strategyBasis?: string | null;
  savedStrategyId?: string | null;
  selectedStrategyId?: string | null;
  dryRun: boolean;
}): string | null {
  const policyMatchesSelected =
    !input.savedStrategyId ||
    !input.selectedStrategyId ||
    input.savedStrategyId === input.selectedStrategyId;
  const basis =
    (policyMatchesSelected ? input.policyBasis : undefined) ??
    input.strategyBasis;
  if (!isWatchBotEquityPctStopBasis(basis)) return null;
  return input.dryRun
    ? "총자본 대비 손절: 모의 계좌 총자산(가상 현금 + 보유 평가)을 기준으로 손실 한도를 계산합니다."
    : "총자본 대비 손절: 증권사 계좌 잔고의 총자산(현금 + 보유 평가, 갱신 시각 확인)을 기준으로 손실 한도를 계산합니다. 총자산을 확인하지 못하거나 갱신이 지연되면 신규 매수를 자동 차단하고, 보유 포지션에는 손절 보류 경고를 표시합니다(일반 청산·보호 손절가·증권사 보호 주문은 유지).";
}

export interface WatchBotEffectivePolicyText {
  sizing: string;
  /** 전략 YAML 진입 크기(없으면 null). 작업이 덮어써도 원본 값. */
  strategySizing: string | null;
  sizingOverriddenByJob: boolean;
  overnight: string;
  entryWindow: string;
  forceExit: string;
}

export type WatchBotSizingNoticeState = "overridden" | "revert_on_save" | null;

/**
 * 폼 안내 상태: 초안이 YAML 을 덮어쓰면 "overridden"(복귀 버튼), 저장본은 덮어쓰지만 초안이 이미
 * 전략 기본값 따름으로 돌아갔으면 "revert_on_save"(저장 안내만), 그 외 null.
 */
export function watchBotSizingNoticeState(
  text: Pick<WatchBotEffectivePolicyText, "strategySizing" | "sizingOverriddenByJob"> | null,
  draftOverrides: boolean,
): WatchBotSizingNoticeState {
  if (!text?.strategySizing) return null;
  if (draftOverrides) return "overridden";
  return text.sizingOverriddenByJob ? "revert_on_save" : null;
}

/** 작업 상세용: 작업 사이징이 전략 YAML 진입 크기를 덮어쓰는 중이면 안내 문구, 아니면 null. */
export function watchBotSizingOverrideNotice(
  policy: WatchBotEffectivePolicy | null | undefined,
): string | null {
  const text = policy ? describeWatchBotEffectivePolicy(policy) : null;
  if (!text?.sizingOverriddenByJob || !text.strategySizing) return null;
  return `전략 YAML 진입 크기(${text.strategySizing})를 작업 설정(${text.sizing})이 덮어쓰고 있습니다`;
}

/** 서버 유효 정책 → 「현재 적용: 값 · 출처」 문구. 오류면 null(호출부가 오류 문구 표시). */
export function describeWatchBotEffectivePolicy(
  policy: WatchBotEffectivePolicy,
): WatchBotEffectivePolicyText | null {
  if (policy.error) return null;
  const after = policy.entry_allowed_after_hhmm;
  const before = policy.entry_allowed_before_hhmm;
  return {
    sizing: formatEffectiveSizing(
      policy.buy_sizing_basis,
      policy.buy_sizing_value,
      policy.sizing_overridden_by_job
        ? undefined
        : { period: policy.strategy_atr_period, multiplier: policy.strategy_atr_multiplier },
    ),
    strategySizing: policy.strategy_buy_sizing_basis
      ? formatEffectiveSizing(
          policy.strategy_buy_sizing_basis,
          policy.strategy_buy_sizing_value,
          { period: policy.strategy_atr_period, multiplier: policy.strategy_atr_multiplier },
        )
      : null,
    sizingOverriddenByJob: policy.sizing_overridden_by_job === true,
    overnight: policy.allow_overnight ? "허용" : "허용 안 함",
    entryWindow:
      after || before
        ? `${after || "--:--"} ~ ${before || "--:--"}`
        : "제한 없음",
    forceExit: policy.force_exit_at_hhmm
      ? policy.force_exit_at_hhmm
      : "없음",
  };
}

/** D540: 전략 YAML 과 작업의 변동성 기간이 다르면 둘 다 나란히 보여준다(서버 적용값 포함). */
export function describeWatchBotVolatilityLookback(
  policy: WatchBotEffectivePolicy | null | undefined,
): string | null {
  if (!policy || policy.error) return null;
  const s = policy.strategy_volatility_lookback_bars;
  const j = policy.job_volatility_lookback_bars;
  if (s == null || j == null || s === j) return null;
  const eff = policy.volatility_lookback_bars;
  return `전략 YAML ${s}봉 · 작업 설정 ${j}봉${eff != null ? ` → ${eff}봉 적용` : ""}`;
}

/** D540: 포트폴리오 위험 한도 5종의 서버 적용값 + 출처 배지 문구. 값이 없으면 null. */
export function describeWatchBotPortfolioLimit(
  policy: WatchBotEffectivePolicy | null | undefined,
  field:
    | "max_open_positions"
    | "daily_loss_limit_pct"
    | "max_drawdown_limit_pct"
    | "min_cash_reserve_pct"
    | "volatility_target",
): string | null {
  if (!policy || policy.error) return null;
  const value =
    field === "volatility_target"
      ? policy.volatility_target_annual_pct
      : policy[field];
  if (value == null) return null;
  const unit = field === "max_open_positions" ? "종목" : "%";
  const label = riskSourceLabel(policy.sources?.[field]);
  return `${value.toLocaleString("ko-KR", { maximumFractionDigits: 3 })}${unit}${label ? ` · ${label}` : ""}`;
}
