import { buildWatchBotStrategySelection } from "@/lib/watch-bot-strategy";
import { normalizeWatchBotStocksForEditor } from "@/lib/watch-bot-stocks";
import { watchBotMarketForStocks } from "@/lib/watch-bot/runtime-events";
import type { WatchBotJobFormStateValues } from "@/components/board/watch-bot/useWatchBotJobFormState";
import type { StrategyInfo } from "@/types/signal";
import type {
  UpsertWatchBotJobRequest,
  WatchBotRiskClassification,
  WatchBotWorkspaceKind,
} from "@/types/watch-bot";

/** 사용자가 입력한 비용만 보낸다. null = 서버 공식 기본 요율(슬리피지는 0). */
function userRate(value: number | null): number | null {
  return value === null || !Number.isFinite(value) ? null : Math.max(0, value);
}

function parseRiskClassifications(
  raw: string,
): Record<string, WatchBotRiskClassification> {
  const trimmed = raw.trim();
  if (!trimmed) return {};
  const parsed: unknown = JSON.parse(trimmed);
  if (!parsed || Array.isArray(parsed) || typeof parsed !== "object") {
    throw new Error("리스크 분류는 종목 코드를 키로 갖는 JSON 객체여야 합니다.");
  }
  return parsed as Record<string, WatchBotRiskClassification>;
}

interface BuildWatchBotJobRequestInput {
  kind: WatchBotWorkspaceKind;
  values: WatchBotJobFormStateValues;
  strategy: StrategyInfo;
  params: Record<string, number | string>;
  id?: string;
  enabled: boolean;
  liveConfirmed: boolean;
}

/** 생성/편집 화면이 공유하는 유일한 watch-bot 저장 payload 조립기. */
export function buildWatchBotJobRequest({
  kind,
  values,
  strategy,
  params,
  id,
  enabled,
  liveConfirmed,
}: BuildWatchBotJobRequestInput): UpsertWatchBotJobRequest {
  const selected = buildWatchBotStrategySelection(strategy);
  // SPL-S8-UI(U34): 「전략 기본값 따름」은 키를 빼서 서버가 YAML 기본값을 쓰게
  // 한다. 사용자가 정한 값은 0/false 라도 확정값으로 보낸다. 진입 크기는
  // basis·값·수량을 함께 보내거나 함께 뺀다(부분 지정 금지).
  const followSizing = values.buySizingFollowsStrategy;
  const sizing = followSizing
    ? {}
    : {
        quantity_per_trade: values.quantityPerTrade,
        buy_sizing_basis: values.buySizingBasis,
        buy_sizing_value:
          values.buySizingBasis === "fixed_quantity"
            ? values.quantityPerTrade
            : values.buySizingValue,
      };
  const overnight =
    values.allowOvernight === null
      ? {}
      : { allow_overnight: values.allowOvernight };
  return {
    id,
    name: values.jobName.trim(),
    strategy_id: selected.strategy_id,
    strategy_name: selected.strategy_name,
    strategy_kind: selected.strategy_kind,
    params,
    builder_state: selected.builder_state,
    stocks: normalizeWatchBotStocksForEditor(values.stocks),
    interval_seconds: values.intervalSeconds,
    ...sizing,
    risk_stop_loss_pct:
      !followSizing &&
      values.buySizingBasis === "risk_per_trade_pct" &&
      values.riskStopLossPct > 0
        ? values.riskStopLossPct
        : null,
    sell_sizing_basis: values.sellSizingBasis,
    sell_sizing_value: values.sellSizingValue,
    signal_timeframe: values.signalTimeframe,
    position_limit_basis: values.positionLimitBasis,
    position_limit_amount:
      values.positionLimitAmount > 0 ? values.positionLimitAmount : null,
    position_limit_ratio_pct:
      values.positionLimitRatioPct > 0 ? values.positionLimitRatioPct : null,
    daily_loss_limit_pct:
      values.dailyLossLimitPct > 0 ? values.dailyLossLimitPct : null,
    max_drawdown_limit_pct:
      values.maxDrawdownLimitPct > 0 ? values.maxDrawdownLimitPct : null,
    consecutive_loss_limit:
      values.consecutiveLossLimit > 0 ? values.consecutiveLossLimit : null,
    max_concurrent_positions:
      values.maxConcurrentPositions > 0 ? values.maxConcurrentPositions : null,
    min_cash_reserve_pct:
      values.minCashReservePct > 0 && values.minCashReservePct < 100
        ? values.minCashReservePct
        : null,
    risk_policy: {
      volatility_target_annual_pct:
        values.volatilityTargetAnnualPct > 0
          ? values.volatilityTargetAnnualPct
          : null,
      volatility_lookback_bars: values.volatilityLookbackBars,
      volatility_max_scale: values.volatilityMaxScale,
      max_account_gross_exposure_pct:
        values.maxAccountGrossExposurePct > 0
          ? values.maxAccountGrossExposurePct
          : null,
      max_account_net_exposure_pct:
        values.maxAccountNetExposurePct > 0
          ? values.maxAccountNetExposurePct
          : null,
      max_symbol_exposure_pct:
        values.maxSymbolExposurePct > 0
          ? values.maxSymbolExposurePct
          : null,
      max_sector_exposure_pct:
        values.maxSectorExposurePct > 0
          ? values.maxSectorExposurePct
          : null,
      max_factor_exposure_pct:
        values.maxFactorExposurePct > 0
          ? values.maxFactorExposurePct
          : null,
      max_pair_correlation:
        values.maxPairCorrelation > 0 ? values.maxPairCorrelation : null,
      correlation_lookback_bars: values.correlationLookbackBars,
      classifications: parseRiskClassifications(values.riskClassificationsJson),
      rejection_rate_limit_pct:
        values.rejectionRateLimitPct > 0
          ? values.rejectionRateLimitPct
          : null,
      rejection_window_orders: values.rejectionWindowOrders,
      rejection_min_samples: values.rejectionMinSamples,
      long_term_thesis: values.longTermThesis.trim() || null,
      long_term_target_price:
        values.longTermTargetPrice > 0 ? values.longTermTargetPrice : null,
      long_term_horizon_date: values.longTermHorizonDate || null,
      long_term_fundamental_metric:
        values.longTermFundamentalMetric.trim() || null,
      long_term_fundamental_baseline:
        values.longTermFundamentalMetric.trim()
          ? values.longTermFundamentalBaseline
          : null,
      long_term_max_deterioration_pct:
        values.longTermFundamentalMetric.trim()
          ? values.longTermMaxDeteriorationPct
          : null,
      expected_dividend_yield_pct:
        values.expectedDividendYieldPct > 0
          ? values.expectedDividendYieldPct
          : null,
      dividend_tax_rate_pct:
        values.expectedDividendYieldPct > 0 ? values.dividendTaxRatePct : null,
    },
    protective_stop_price:
      values.protectiveStopPrice > 0 ? values.protectiveStopPrice : null,
    protective_take_profit_price:
      values.protectiveTakeProfitPrice > 0
        ? values.protectiveTakeProfitPrice
        : null,
    use_broker_stop: values.useBrokerStop,
    broker_stop_slippage_pct:
      values.useBrokerStop && values.brokerStopSlippagePct != null && values.brokerStopSlippagePct > 0
        ? values.brokerStopSlippagePct
        : null,
    broker_stop_trailing_ratchet: values.useBrokerStop && values.brokerStopTrailingRatchet,
    rebalance_cadence: values.rebalanceCadence || null,
    order_price_type: values.orderPriceType === "limit" ? "limit" : null,
    limit_slippage_cap_pct:
      values.orderPriceType === "limit" ? values.limitSlippageCapPct : null,
    approval_mode: values.approvalMode,
    allow_auto_protective_exit:
      values.approvalMode === "manual" && values.allowAutoProtectiveExit,
    execution_policy: {
      limit_timeout_seconds:
        values.orderPriceType === "limit" && values.limitTimeoutSeconds > 0
          ? values.limitTimeoutSeconds
          : null,
      // 잔량 재주문을 고르고 횟수를 0 으로 두면 코어 기본값(1회)과 같게 보낸다.
      max_cancel_replace:
        values.orderPriceType !== "limit"
          ? null
          : values.partialFillPolicy === "replace_remaining"
            ? Math.min(3, Math.max(1, values.maxCancelReplace))
            : values.maxCancelReplace,
      partial_fill_policy:
        values.orderPriceType === "limit" ? values.partialFillPolicy : null,
      slicing_mode: values.slicingMode || null,
      slice_count: values.slicingMode ? values.sliceCount : null,
      slice_interval_seconds: values.slicingMode
        ? values.sliceIntervalSeconds
        : null,
      max_book_participation_pct: values.slicingMode
        ? values.maxBookParticipationPct
        : null,
      venue_routing: values.venueRouting,
      fixed_venue: values.fixedVenue || null,
      fallback_venue: values.fallbackVenue || null,
      krx_fee_bps: userRate(values.krxFeeBps),
      nxt_fee_bps: userRate(values.nxtFeeBps),
    },
    paper_starting_cash: Math.max(1, Math.round(values.paperStartingCash)),
    commission_rate_pct: userRate(values.commissionRatePct),
    tax_rate_pct: userRate(values.taxRatePct),
    slippage_rate_pct: userRate(values.slippageRatePct),
    dry_run: kind === "dry-run",
    auto_sell: values.autoSell,
    block_buy_on_vi: values.blockBuyOnVi,
    enabled,
    cooldown_seconds: values.cooldownSeconds,
    entry_allowed_after_hhmm: values.entryAllowedAfterHhmm || null,
    entry_allowed_before_hhmm: values.entryAllowedBeforeHhmm || null,
    force_exit_at_hhmm: values.forceExitAtHhmm || null,
    ...overnight,
    market_session: values.marketSession || null,
    // D513: 국장 잡 payload 는 기존과 완전히 같게 두고, 미장 잡에서만 싣는다.
    ...(watchBotMarketForStocks(values.stocks) === "us"
      ? { us_daily_signal_timing: values.usDailySignalTiming }
      : {}),
    live_confirmed: kind === "live-order" && liveConfirmed,
  };
}
