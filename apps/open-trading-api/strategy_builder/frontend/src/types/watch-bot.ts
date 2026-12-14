import type { BuilderState } from "./builder";
import type { StrategyTimeframe } from "./signal";

// N7-F: server quote health, never inferred from the displayed candle close.
export interface WatchBotProtection {
  protection_status?: "active" | "degraded";
  since?: string | null;
  last_fresh_quote_at?: string | null;
  /** Milliseconds since the observed quote; null means no observation. */
  quote_age?: number | null;
  reason?: string | null;
}

export type PositionLimitBasis = "evaluation" | "purchase";
export type WatchBotWorkspaceKind = "dry-run" | "live-order";
export type WatchBotBuySizingBasis =
  | "fixed_quantity"
  | "available_cash_pct"
  | "risk_per_trade_pct";
export type WatchBotSellSizingBasis = "full" | "fixed_quantity" | "holding_pct";

export interface WatchBotStock {
  code: string;
  name: string;
  exchange?: string;
  exchange_name?: string;
  position_limit_amount?: number | null;
  position_limit_ratio_pct?: number | null;
}

export interface WatchBotRiskClassification {
  sector?: string | null;
  sector_source?: string | null;
  factors?: string[];
}

export interface WatchBotRiskPolicy {
  research_run_id?: string | null;
  research_confidence?: string | null;
  research_confidence_source?: string | null;
  research_sizing_multiplier?: number | null;
  regime_source?: string | null;
  regime_update_every_bars?: number | null;
  regime_bull_on_score?: number | null;
  regime_bull_off_score?: number | null;
  regime_bull_weight?: number | null;
  regime_bear_weight?: number | null;
  long_term_thesis?: string | null;
  long_term_target_price?: number | null;
  long_term_horizon_date?: string | null;
  long_term_fundamental_metric?: string | null;
  long_term_fundamental_baseline?: number | null;
  long_term_max_deterioration_pct?: number | null;
  expected_dividend_yield_pct?: number | null;
  dividend_tax_rate_pct?: number | null;
  volatility_target_annual_pct?: number | null;
  volatility_lookback_bars?: number | null;
  volatility_max_scale?: number | null;
  max_account_gross_exposure_pct?: number | null;
  max_account_net_exposure_pct?: number | null;
  max_symbol_exposure_pct?: number | null;
  max_sector_exposure_pct?: number | null;
  max_factor_exposure_pct?: number | null;
  max_pair_correlation?: number | null;
  correlation_lookback_bars?: number | null;
  classifications?: Record<string, WatchBotRiskClassification>;
  rejection_rate_limit_pct?: number | null;
  rejection_window_orders?: number | null;
  rejection_min_samples?: number | null;
}

export interface WatchBotExecutionPolicy {
  limit_timeout_seconds?: number | null;
  max_cancel_replace?: number | null;
  partial_fill_policy?: "keep" | "cancel_remaining" | "replace_remaining" | null;
  slicing_mode?: "twap" | "participation" | null;
  slice_count?: number | null;
  slice_interval_seconds?: number | null;
  max_book_participation_pct?: number | null;
  venue_routing?: "selected_session" | "fixed" | "best_explicit" | null;
  fixed_venue?: "KRX" | "NXT" | null;
  fallback_venue?: "KRX" | "NXT" | null;
  krx_fee_bps?: number | null;
  nxt_fee_bps?: number | null;
}

export interface WatchBotRiskUsage {
  status: string;
  scope: string;
  currency: string;
  equity: number;
  gross_exposure: number;
  net_exposure: number;
  symbol_exposure: Record<string, number>;
  sector_exposure: Record<string, number>;
  factor_exposure: Record<string, number>;
  unclassified_symbols: string[];
  max_observed_correlation?: number | null;
  daily_entry_orders: number;
  rejection_samples: number;
  rejection_rate_pct?: number | null;
  blocked_reason?: string | null;
  updated_at?: string | null;
}

export interface WatchBotOrderAttempt {
  timestamp: string;
  side: string;
  status: "accepted" | "rejected" | "unknown" | "simulated" | string;
}

export interface WatchBotJobConfig {
  block_buy_on_vi?: boolean;
  vi_block_migrated_from_market_halt?: boolean;
  id: string;
  name: string;
  strategy_id: string;
  strategy_name: string;
  strategy_kind: string;
  params: Record<string, unknown>;
  builder_state?: BuilderState | Record<string, unknown> | null;
  stocks: WatchBotStock[];
  interval_seconds: number;
  quantity_per_trade?: number | null;
  buy_sizing_basis?: WatchBotBuySizingBasis | null;
  buy_sizing_value?: number | null;
  /** A1: 손절 거리(%) — risk_per_trade_pct 사이징에서 주수 환산. */
  risk_stop_loss_pct?: number | null;
  sell_sizing_basis?: WatchBotSellSizingBasis;
  sell_sizing_value?: number;
  signal_timeframe: StrategyTimeframe;
  us_daily_signal_timing?: UsDailySignalTiming;
  position_limit_basis: PositionLimitBasis;
  position_limit_amount?: number | null;
  position_limit_ratio_pct?: number | null;
  /** A5: 일일 손실 서킷 — 당일 시작자산 대비 손실 한도(%). */
  daily_loss_limit_pct?: number | null;
  /** A6: 드로다운 서킷 — 고점 대비 드로다운 한도(%). */
  max_drawdown_limit_pct?: number | null;
  /** A7: 연속 손실 서킷 — N연속 손절 시 신규 진입 중단. */
  consecutive_loss_limit?: number | null;
  /** A3: 동시 보유 종목 수 상한 — 신규 종목 진입만 제한(추가매수는 허용). */
  max_concurrent_positions?: number | null;
  /** R5a: 최소 현금 유보 비율(총자산 대비 %, 0 이상 100 미만). */
  min_cash_reserve_pct?: number | null;
  risk_policy?: WatchBotRiskPolicy;
  /** D2: 표시 통화 절대가 보호 손절가 — 보유 중 이 가격 이하면 강제 청산. */
  protective_stop_price?: number | null;
  /** D2: 표시 통화 절대가 보호 익절가 — 보유 중 이 가격 이상이면 강제 청산. */
  protective_take_profit_price?: number | null;
  /** B2: 브로커 잔류 스톱 사용(진입 시 KIS CNDT_PRIC로 보호스톱 발주, OCO). 기본 false. */
  use_broker_stop?: boolean;
  /** W3: 증권사 손절 슬리피지 여유(%) — 비움/0 이면 지정가 = 트리거. 0~10. */
  broker_stop_slippage_pct?: number | null;
  /** W3: 증권사 추적 상향 갱신(취소→대사 확정→재등록 체인, 정정 TR 미사용). 기본 false. */
  broker_stop_trailing_ratchet?: boolean;
  /** L4: 리밸런싱 주기 — 신규 진입을 주기 첫 사이클로 제한(가치 포트폴리오). */
  rebalance_cadence?: "weekly" | "monthly" | "quarterly" | null;
  /** B1: 주문 가격 유형 — "market"(기본) | "limit"(슬리피지 캡 마케터블 리밋). */
  order_price_type?: "market" | "limit" | null;
  /** B1: limit일 때 시장 대비 최대 슬리피지 캡(%). */
  limit_slippage_cap_pct?: number | null;
  approval_mode?: "manual" | "automatic";
  /** U1: 수동 승인 모드에서도 손절 등 하드 보호 청산은 승인 없이 자동 실행(기본 false). */
  allow_auto_protective_exit?: boolean;
  approval_policy_version?: number;
  execution_policy?: WatchBotExecutionPolicy;
  paper_starting_cash: number;
  commission_rate_pct?: number | null;
  tax_rate_pct?: number | null;
  slippage_rate_pct?: number | null;
  dry_run: boolean;
  auto_sell: boolean;
  enabled: boolean;
  cooldown_seconds: number;
  entry_allowed_after_hhmm?: string | null;
  entry_allowed_before_hhmm?: string | null;
  force_exit_at_hhmm?: string | null;
  allow_overnight?: boolean | null;
  execution_provider?: string;
  execution_profile?: string;
  market_session?: string | null;
  /** beta/alpha 실제 해석 결과: `종목/node id` → benchmark target. */
  benchmark_resolutions?: Record<string, string>;
  created_at: string;
  updated_at: string;
}

export interface WatchBotJobRuntime extends WatchBotProtection {
  buy_halt?: { reason: string; since: string } | null;
  max_daily_buys_per_symbol?: number | null;
  daily_buy_date?: string;
  /** Completed scalar sample, integer microseconds; rings remain server memory. */
  last_cycle_metrics?: WatchBotCycleMetrics | null;
  status: string;
  last_run_at?: string | null;
  next_run_at?: string | null;
  last_error?: string | null;
  total_cycles: number;
  total_orders: number;
  total_dry_runs: number;
  total_failures: number;
  last_order_at?: string | null;
  last_checkpoint_at?: string | null;
  last_checkpoint_phase?: string | null;
  last_checkpoint_message?: string | null;
  recovery_note?: string | null;
  event_sources?: Record<string, WatchBotEventSourceStatus>;
  risk_usage?: WatchBotRiskUsage;
  order_attempts?: WatchBotOrderAttempt[];
}

export interface WatchBotBlockRecord {
  timestamp: string;
  first_seen_at: string;
  count: number;
  signal_label: string;
  status: string;
  message: string;
}

export interface WatchBotCycleMetrics {
  logical_cycle_total: number | null;
  evaluation_attempt_total: number;
  stages: Record<"workspace_universe" | "quotes_prefilter" | "account_reconcile" |
    "store_history" | "forming_candles" | "indicators_graph" | "decision_risk" |
    "order_transport" | "persistence", number>;
  remainder: number;
  attempts: number;
  trigger: "poll" | "manual" | "quote_tick" | "order_fill" | "position_closed" | "other";
  dry_run: boolean;
  success: boolean;
  stock_count: number;
  code_revision: string;
  interval_seconds: number;
  signal_timeframe: string;
}

export interface WatchBotEventSourceStatus {
  status: string;
  message: string;
  updated_at: string;
  reconnects: number;
  rejected_frames: number;
  last_rejected_at?: string | null;
  last_rejected_reason?: string | null;
}

export interface WatchBotAccountSnapshot {
  source: string;
  basis: PositionLimitBasis | string;
  deposit: number | null;
  purchase_amount: number | null;
  eval_amount: number | null;
  total_eval: number | null;
  available_cash: number | null;
  total_equity: number | null;
  updated_at?: string | null;
  note?: string | null;
}

export interface WatchBotPortfolioAccount {
  key: string;
  provider: string;
  profile: string;
  account: string;
  currency: string;
  money_scale: number;
  stale: boolean;
  snapshot: WatchBotAccountSnapshot;
}

export interface WatchBotPortfolioPosition {
  key: string;
  provider: string;
  profile: string;
  account: string;
  currency: string;
  money_scale: number;
  stock_code: string;
  stock_name: string;
  quantity: number;
  avg_price: number | null;
  current_price: number | null;
  eval_amount: number | null;
  stale: boolean;
  observed_at?: string | null;
}

export interface WatchBotPerformanceSummary {
  initial_capital: number;
  current_equity: number;
  cash_balance: number;
  position_value: number;
  realized_pnl: number;
  unrealized_pnl: number;
  total_pnl: number;
  total_return_pct?: number | null;
  max_drawdown_pct?: number | null;
  closed_trades: number;
  winning_trades: number;
  losing_trades: number;
  win_rate_pct?: number | null;
  // F1 — 서킷브레이커 추적값(테마 A에서 영속화, 통합 리스크 대시보드 headroom).
  day_start_equity?: number | null;
  day_start_date?: string | null;
  peak_equity?: number | null;
  /** 미확인 비용 상한 합. 서킷 기준 평가금액 = current_equity − cost_reserve(시작·고점도 같은 기준). */
  cost_reserve?: number | null;
  consecutive_losses?: number | null;
  updated_at?: string | null;
}

/**
 * S4 — 대시보드 스파크라인용 equity 커브 꼬리(최근 ≤100pt 다운샘플).
 * 구 백엔드 컨테이너는 이 필드를 보내지 않으므로 반드시 optional 로 다루고,
 * 부재/빈 배열이면 스파크라인을 조용히 숨긴다.
 */
export interface WatchBotEquityTailPoint {
  /** RFC3339 시각 문자열 */
  t: string;
  equity: number;
}

export interface WatchBotEquityPoint {
  timestamp: string;
  equity: number;
  cash: number;
  position_value: number;
  realized_pnl: number;
  unrealized_pnl: number;
  total_pnl: number;
  return_pct: number;
  drawdown_pct: number;
}

export interface WatchBotFill {
  id: string;
  timestamp: string;
  stock_code: string;
  stock_name: string;
  side: string;
  quantity: number;
  price: number;
  amount: number;
  gross_amount?: number | null;
  fee_amount?: number | null;
  tax_amount?: number | null;
  /** WTS #33: 체결일 요율 기준 추정 수수료(정산 전 값 또는 정산 시 비교용). */
  estimated_fee_amount?: number | null;
  /** WTS #33: 체결일 요율 기준 추정 매도 세금(정산 시 비교용). */
  estimated_tax_amount?: number | null;
  slippage_amount?: number | null;
  dry_run: boolean;
  provider?: string;
  profile?: string;
  account?: string;
  client_intent_id?: string | null;
  order_id?: string | null;
  submitted_quantity?: number | null;
  remaining_quantity?: number | null;
  reconciliation_status?: string | null;
  reconciled_at?: string | null;
  note?: string | null;
  realized_pnl?: number | null;
  position_qty_after?: number | null;
  /** AU-W-COST-F4: 국내 ETF/ETN 배당소득세(KRW). estimate 는 예상 세액, 없으면 미확인. */
  fund_tax?: {
    kind: string;
    basis_price?: string | null;
    estimate?: number | null;
  } | null;
  cost_settled?: boolean;
}

/** 코어 `watch_bot::broker_stop::State` 의 공개 직렬화(원문 `raw` 없음). */
export type WatchBotBrokerStopPhase =
  | "CancelPending" | "CancelAccepted" | "CancelUnknown" | "Ready" | "ExitPending"
  | "RestoreDue" | "RestorePending" | "Active" | "Gap" | "Terminal";

export interface WatchBotBrokerStopProtection {
  phase: WatchBotBrokerStopPhase;
  cancel_operation_id: string;
  stop: {
    order_no: string;
    venue: string;
    ordered: number;
    trigger_price: number;
    limit_price: number;
  };
  trading_date: string;
  owner_ack?: { cancelled_quantity?: number | null } | null;
  reason?: string | null;
  protection_text?: string | null;
  trigger_source?: string | null;
  waiting_for_session?: boolean;
}

/** One of exactly four condition outcomes of the last evaluation. */
export type WatchBotExplainStatus = "met" | "unmet" | "unreached" | "error";

export interface WatchBotExplainCondition {
  node_id: string;
  title: string;
  status: WatchBotExplainStatus;
  operator?: string | null;
  left_label?: string;
  left_value?: number | null;
  right_label?: string;
  right_value?: number | null;
  /** Original error text; present for `status: "error"`. */
  error?: string | null;
}

export interface WatchBotExplainIndicator {
  node_id: string;
  title: string;
  indicator_id: string;
  series_target: string;
  series_timeframe: string;
  value?: number | null;
}

/** Why the last graph evaluation decided what it did (diagnostic; stock detail only). */
export interface WatchBotSignalExplain {
  /** Unix seconds of the evaluated bar. */
  evaluated_bar_ts?: number | null;
  signal_action: "buy" | "sell" | "hold" | string;
  signal_reason: string;
  conditions: WatchBotExplainCondition[];
  indicators: WatchBotExplainIndicator[];
}

export interface WatchBotIndicatorSeriesPoint {
  /** Unix seconds, same clock as the chart candles. */
  time: number;
  value: number;
}

export interface WatchBotIndicatorSeriesLine {
  node_id: string;
  title: string;
  indicator_id: string;
  placement: "overlay" | "oscillator";
  points: WatchBotIndicatorSeriesPoint[];
}

export interface WatchBotIndicatorSeriesData {
  available: boolean;
  reason?: string | null;
  timeframe: string;
  evaluated_timeframe: string;
  series: WatchBotIndicatorSeriesLine[];
}

export interface WatchBotStockRuntime extends WatchBotProtection {
  last_explain?: WatchBotSignalExplain | null;
  broker_stop_order_no?: string | null;
  broker_stop_trigger_price?: number | null;
  broker_stop_limit_price?: number | null;
  broker_stop_trigger_source?: string | null;
  broker_stop_protection?: WatchBotBrokerStopProtection | null;
  protect?: {
    cursor_ts?: number | null;
    gap?: { from_ts: number; to_ts?: number | null; reason: string; since: number } | null;
    peak?: number | null;
    trail_armed: boolean;
    protect_armed: boolean;
    protect_line?: number | null;
    exit_level?: number | null;
    latched: boolean;
    latch_reason?: string | null;
  };
  protect_rebases?: { from_cursor_ts?: number | null; to_cursor_ts: number; reason: string; operator: string; at: string }[];
  daily_buys?: { date: string; confirmed_ids: string[]; reserved_ids: Record<string, string> };

  code: string;
  name: string;
  exchange?: string | null;
  exchange_name?: string | null;
  last_signal_action?: string | null;
  last_signal_reason?: string | null;
  last_signal_strength?: number | null;
  last_signal_at?: string | null;
  last_price?: number | null;
  holding_qty?: number | null;
  holding_eval_amount?: number | null;
  holding_purchase_amount?: number | null;
  holding_ratio_pct?: number | null;
  holding_ratio_basis?: PositionLimitBasis | null;
  pending_qty?: number | null;
  last_order_action?: string | null;
  last_order_status?: string | null;
  last_order_message?: string | null;
  last_order_id?: string | null;
  last_order_at?: string | null;
  last_attempt_at?: string | null;
  last_processed_signal_key?: string | null;
  strategy_qty?: number | null;
  strategy_avg_entry_price?: number | null;
  strategy_cost_amount?: number | null;
  strategy_market_value?: number | null;
  strategy_realized_pnl?: number | null;
  /** 해결 못 한 체결 비용의 보수적 상한(실현손익과 별도, 손실 서킷에 반영). */
  strategy_cost_reserve?: number | null;
  strategy_unrealized_pnl?: number | null;
  strategy_closed_trades: number;
  strategy_winning_trades: number;
  strategy_losing_trades: number;
  curve_base_price?: number | null;
  strategy_peak_price?: number | null;
  strategy_trough_price?: number | null;
  trailing_active: boolean;
  trailing_reference_price?: number | null;
  current_regime?: string | null;
  current_regime_score?: number | null;
  opening_range_high?: number | null;
  opening_range_low?: number | null;
  opening_range_mid?: number | null;
  opening_range_range_pct?: number | null;
}

export interface WatchBotWorkspaceSettings {
  paper_starting_cash: number;
  updated_at?: string | null;
}

export interface WatchBotEvent {
  id: string;
  timestamp: string;
  level: string;
  kind: string;
  stock_code?: string | null;
  stock_name?: string | null;
  action?: string | null;
  message: string;
  dry_run: boolean;
  order_id?: string | null;
  /** D541: 프로세스 단조 증가 숫자 순번(레거시 이벤트는 없음). 문자열 정렬 금지. */
  seq?: number | null;
  alert_kind?: WatchBotAlertKind | null;
  job_id?: string | null;
  job_name?: string | null;
  price?: number | null;
  quantity?: number | null;
}

export type WatchBotAlertKind =
  | "order_filled"
  | "order_rejected"
  | "protective_exit"
  | "risk_trip"
  | "buy_halt"
  | "kill_switch"
  | "system_error";

export interface WatchBotChannelStatus {
  last_attempt_at?: string | null;
  last_success_at?: string | null;
  last_error?: string | null;
  consecutive_failures: number;
}

/** 외부 알림 설정 응답: 원문 URL·토큰은 없고 마스킹 값만 온다. */
export interface WatchBotNotificationSettings {
  webhook_enabled: boolean;
  webhook_configured: boolean;
  webhook_url_masked: string | null;
  telegram_enabled: boolean;
  telegram_configured: boolean;
  telegram_bot_token_masked: string | null;
  telegram_chat_id_masked: string | null;
  enabled_alert_kinds: WatchBotAlertKind[];
  available_alert_kinds: WatchBotAlertKind[];
  delivery_status: {
    webhook: WatchBotChannelStatus;
    telegram: WatchBotChannelStatus;
    last_dispatched_event_seq: number;
  };
}

export interface WatchBotNotificationSettingsUpdate {
  webhook_enabled?: boolean;
  webhook_url?: string;
  clear_webhook_url?: boolean;
  telegram_enabled?: boolean;
  telegram_bot_token?: string;
  telegram_chat_id?: string;
  clear_telegram_token?: boolean;
  clear_telegram_chat_id?: boolean;
  enabled_alert_kinds?: WatchBotAlertKind[];
}

export interface WatchBotOrderTimelineEntry {
  id: string;
  timestamp: string;
  phase: "intent" | "broker_submit" | "reconciliation" | "broker_event" | string;
  status: string;
  source: string;
  side: string;
  quantity: number;
  remaining_quantity?: number | null;
  client_intent_id?: string | null;
  order_id?: string | null;
  provider: string;
  profile: string;
  account: string;
  message?: string | null;
}

export interface WatchBotPersistedJob {
  ownership?: { positions: Record<string, { diagnostic?: { mismatch_status?: string; mismatch_message?: string; scope_status?: string; scope_message?: string } }> };
  currency: string;
  money_scale: number;
  config: WatchBotJobConfig;
  runtime: WatchBotJobRuntime;
  account: WatchBotAccountSnapshot;
  performance: WatchBotPerformanceSummary;
  equity_curve: WatchBotEquityPoint[];
  symbol_curves: Record<string, Record<string, number>>;
  benchmark_curves: Record<string, Record<string, number>>;
  fills: WatchBotFill[];
  stocks: WatchBotStockRuntime[];
  events: WatchBotEvent[];
  approval_candidates?: WatchBotApprovalCandidate[];
  research_outcomes?: WatchBotResearchOutcome[];
  execution_plans?: Array<Record<string, unknown>>;
}

export interface WatchBotApprovalCandidate {
  id: string;
  signal_key: string;
  stock_code: string;
  side: string;
  proposed_quantity: number;
  approved_quantity?: number | null;
  status: "pending" | "approved" | "rejected" | "consumed" | "superseded" | string;
  guards_passed_at: string;
  decided_at?: string | null;
  decision_note?: string | null;
}

export interface WatchBotResearchOutcome {
  id: string;
  research_run_id: string;
  ticker: string;
  thesis: string;
  source: string;
  realized_pnl: number;
  raw_return_pct?: number | null;
  currency: string;
  opened_at?: string | null;
  closed_at: string;
  holding_seconds?: number | null;
  fill_order_id?: string | null;
}

/** SPL-S8-UI: workspace.rs effective_policy_view — effective_policy::resolve 결과. */
export type WatchBotEffectivePolicySource =
  | "request"
  | "request_overlay"
  | "request_partial"
  | "risk"
  | "merged_conservative"
  | "watch_bot"
  | "position_sizing"
  | "default"
  | "unresolved";

export interface WatchBotEffectivePolicy {
  allow_overnight: boolean;
  entry_allowed_after_hhmm?: string | null;
  entry_allowed_before_hhmm?: string | null;
  force_exit_at_hhmm?: string | null;
  buy_sizing_basis?: string | null;
  buy_sizing_value?: number | null;
  /** 전략 YAML position_sizing 원본(작업이 덮어써도 그대로). */
  strategy_buy_sizing_basis?: string | null;
  strategy_buy_sizing_value?: number | null;
  /** 작업 사이징이 전략 YAML position_sizing 을 덮어쓰는 중. */
  sizing_overridden_by_job?: boolean;
  /** 전략 risk.stop_loss 가 켜져 있을 때의 손절 기준(entry_pct | equity_pct)과 비율. */
  stop_loss_basis?: string | null;
  stop_loss_pct?: number | null;
  /** R5a/D540: 서버가 YAML↔작업을 보수적으로 병합한 포트폴리오 한도(출처는 sources). */
  max_open_positions?: number | null;
  daily_loss_limit_pct?: number | null;
  max_drawdown_limit_pct?: number | null;
  min_cash_reserve_pct?: number | null;
  volatility_target_annual_pct?: number | null;
  volatility_lookback_bars?: number | null;
  volatility_max_scale?: number | null;
  strategy_volatility_lookback_bars?: number | null;
  job_volatility_lookback_bars?: number | null;
  strategy_atr_period?: number | null;
  strategy_atr_multiplier?: number | null;
  /** 키: allow_overnight·entry_allowed_after_hhmm·entry_allowed_before_hhmm·force_exit_at_hhmm·buy_sizing */
  sources: Record<string, WatchBotEffectivePolicySource | string>;
  error?: string | null;
}

/** D513 — 미장 일봉 신호 시점. 기본값은 야간 정산 뒤. */
export type UsDailySignalTiming = "after_settlement" | "at_market_close";

export interface WatchBotJobSummary extends WatchBotProtection {
  currency: string;
  money_scale: number;
  id: string;
  name: string;
  strategy_id: string;
  strategy_name: string;
  strategy_kind: string;
  strategy_snapshot_sha256?: string | null;
  strategy_description?: string | null;
  strategy_tags?: string[];
  strategy_params?: Record<string, unknown>;
  enabled: boolean;
  dry_run: boolean;
  auto_sell: boolean;
  interval_seconds: number;
  quantity_per_trade?: number | null;
  buy_sizing_basis?: WatchBotBuySizingBasis | null;
  buy_sizing_value?: number | null;
  sell_sizing_basis?: WatchBotSellSizingBasis;
  sell_sizing_value?: number;
  signal_timeframe: StrategyTimeframe;
  us_daily_signal_timing?: UsDailySignalTiming;
  position_limit_basis: PositionLimitBasis;
  position_limit_amount?: number | null;
  position_limit_ratio_pct?: number | null;
  stock_limit_amount_count: number;
  stock_limit_ratio_count: number;
  stock_limit_ratio_enabled: boolean;
  // F1 — 리스크 한도(서킷브레이커/동시보유/보호스톱) — 통합 리스크 대시보드.
  daily_loss_limit_pct?: number | null;
  max_drawdown_limit_pct?: number | null;
  consecutive_loss_limit?: number | null;
  max_concurrent_positions?: number | null;
  /** R5a: 최소 현금 유보 비율(총자산 대비 %, 0 이상 100 미만). */
  min_cash_reserve_pct?: number | null;
  risk_policy?: WatchBotRiskPolicy;
  risk_usage?: WatchBotRiskUsage;
  approval_mode?: "manual" | "automatic";
  /** U1: 수동 승인 모드에서도 손절 등 하드 보호 청산은 승인 없이 자동 실행(기본 false). */
  allow_auto_protective_exit?: boolean;
  approval_policy_version?: number;
  approval_policy_status?: "ready" | "admission_required" | string;
  ownership_status?: "ready" | "admission_required" | "uninitialized" | string;
  ownership_ambiguous_symbols?: string[];
  ownership_issues?: WatchBotOwnershipIssue[];
  ownership_adjustment_history?: WatchBotOwnershipAdjustment[];
  execution_policy?: WatchBotExecutionPolicy;
  approval_candidates?: WatchBotApprovalCandidate[];
  protective_stop_price?: number | null;
  protective_take_profit_price?: number | null;
  buy_halt?: { reason: string; since: string } | null;
  last_cycle_metrics?: WatchBotCycleMetrics | null;
  status: string;
  last_run_at?: string | null;
  next_run_at?: string | null;
  last_error?: string | null;
  last_checkpoint_at?: string | null;
  last_checkpoint_phase?: string | null;
  last_checkpoint_message?: string | null;
  recovery_note?: string | null;
  stock_count: number;
  total_cycles: number;
  total_orders: number;
  total_failures: number;
  paper_starting_cash?: number | null;
  commission_rate_pct?: number | null;
  tax_rate_pct?: number | null;
  slippage_rate_pct?: number | null;
  entry_allowed_after_hhmm?: string | null;
  entry_allowed_before_hhmm?: string | null;
  force_exit_at_hhmm?: string | null;
  allow_overnight?: boolean | null;
  /** SPL-S8-UI: 서버가 해석한 실제 유효 정책(값·출처). 화면은 그대로 표시만 한다. */
  effective_policy?: WatchBotEffectivePolicy | null;
  execution_provider?: string;
  execution_profile?: string;
  market_session?: string | null;
  benchmark_resolutions?: Record<string, string>;
  event_sources?: Record<string, WatchBotEventSourceStatus>;
  account: WatchBotAccountSnapshot;
  performance: WatchBotPerformanceSummary;
  /** S4 — 잡별 equity 꼬리(구 백엔드 미지원: optional, 부재 시 스파크라인 숨김) */
  equity_tail?: WatchBotEquityTailPoint[];
}

export interface WatchBotOwnershipIssue {
  stock_code: string;
  kind: string;
  severity: string;
  status: string;
  message: string;
  provenance_source: string;
  provider: string;
  profile: string;
  account: string;
  job_owned_quantity: number;
  account_owned_total?: number | null;
  broker_quantity?: number | null;
  allocation_ambiguous: boolean;
  performance_discontinuity: boolean;
  last_operator_adjustment?: WatchBotOwnershipAdjustment | null;
  updated_at?: string | null;
}

export interface WatchBotOwnershipAdjustment {
  stock_code: string;
  decision: string;
  before_quantity: number;
  after_quantity: number;
  preserved_avg_entry_price?: number | null;
  previous_provider?: string;
  previous_profile?: string;
  previous_account?: string;
  next_provider?: string;
  next_profile?: string;
  next_account?: string;
  adjusted_at: string;
}

export interface WatchBotDashboardStockRow {
  currency: string;
  money_scale: number;
  job_id: string;
  job_name: string;
  code: string;
  name: string;
  last_signal_action?: string | null;
  last_signal_reason?: string | null;
  /**
   * S4 — 감시 종목 보드의 신호 강도 배지·"신호 시각순" 정렬·손익 열/"손익순" 정렬용.
   * 구 백엔드 컨테이너는 이 필드들을 보내지 않으므로 optional — 부재 시 테이블이
   * 손익 열·해당 정렬 옵션을 조용히 숨긴다(WatchBotStockTable 방어).
   */
  last_signal_strength?: number | null;
  last_signal_at?: string | null;
  strategy_unrealized_pnl?: number | null;
  last_price?: number | null;
  holding_qty?: number | null;
  strategy_qty?: number | null;
  pending_qty?: number | null;
  last_order_status?: string | null;
  last_order_at?: string | null;
  strategy_peak_price?: number | null;
  strategy_trough_price?: number | null;
  trailing_active: boolean;
  trailing_reference_price?: number | null;
  current_regime?: string | null;
  current_regime_score?: number | null;
  opening_range_high?: number | null;
  opening_range_low?: number | null;
}

export interface WatchBotDashboardData {
  user_id: string;
  mode: string;
  workspace_kind: WatchBotWorkspaceKind;
  currency: string;
  money_scale: number;
  kill_switch: boolean;
  settings: WatchBotWorkspaceSettings;
  account: WatchBotAccountSnapshot;
  account_sources: WatchBotPortfolioAccount[];
  portfolio_positions: WatchBotPortfolioPosition[];
  performance: WatchBotPerformanceSummary;
  jobs: WatchBotJobSummary[];
  stocks: WatchBotDashboardStockRow[];
  /** S4 — 워크스페이스 equity 꼬리(구 백엔드 미지원: optional, 부재 시 스파크라인 숨김) */
  equity_tail?: WatchBotEquityTailPoint[];
  /** D541: 최근 알림 이벤트 30건(seq 내림차순). 구 백엔드는 없음. */
  recent_events?: WatchBotEvent[];
}

export interface WatchBotStockDetailData {
  user_id: string;
  mode: string;
  workspace_kind: WatchBotWorkspaceKind;
  currency: string;
  money_scale: number;
  job_id: string;
  job_name: string;
  strategy_id: string;
  strategy_name: string;
  signal_timeframe: string;
  us_daily_signal_timing?: UsDailySignalTiming;
  market_session?: string | null;
  commission_rate_pct?: number | null;
  tax_rate_pct?: number | null;
  slippage_rate_pct?: number | null;
  stock: WatchBotStockRuntime;
  performance: WatchBotPerformanceSummary;
  ownership_issues?: WatchBotOwnershipIssue[];
  ownership_adjustment_history?: WatchBotOwnershipAdjustment[];
  fills: WatchBotFill[];
  order_timeline: WatchBotOrderTimelineEntry[];
  journal_entries: WatchBotJournalEntry[];
  events: WatchBotEvent[];
  recent_blocks?: WatchBotBlockRecord[];
  job_last_error?: string | null;
  job_buy_halt?: { reason: string; since: string } | null;
  job_last_cycle_metrics?: WatchBotCycleMetrics | null;
  protective_stop_price?: number | null;
  protective_take_profit_price?: number | null;
}

export interface WatchBotJournalEntry {
  id: string;
  stock_code: string;
  strategy_id: string;
  compared_strategy_ids: string[];
  thesis: string;
  evidence: string[];
  screenshot_refs: string[];
  postmortem: string;
  created_at: string;
  updated_at: string;
}

export interface UpsertWatchBotJournalRequest {
  id?: string;
  stock_code: string;
  strategy_id?: string;
  compared_strategy_ids?: string[];
  thesis?: string;
  evidence?: string[];
  screenshot_refs?: string[];
  postmortem?: string;
}

export interface WatchBotKillSwitchData {
  user_id: string;
  mode: string;
  workspace_kind: WatchBotWorkspaceKind;
  kill_switch: boolean;
}

export interface WatchBotWorkspaceSettingsData {
  user_id: string;
  mode: string;
  workspace_kind: WatchBotWorkspaceKind;
  settings: WatchBotWorkspaceSettings;
}

export interface UpdateWatchBotWorkspaceSettingsRequest {
  paper_starting_cash?: number | null;
}

export interface UpsertWatchBotJobRequest {
  block_buy_on_vi?: boolean;
  id?: string;
  client_request_id?: string;
  name: string;
  strategy_id: string;
  strategy_name: string;
  strategy_kind: string;
  params: Record<string, unknown>;
  builder_state?: BuilderState | Record<string, unknown>;
  stocks: WatchBotStock[];
  interval_seconds: number;
  /** SPL-S8-UI: 키 누락(서버에서는 null 도 같음) = 「전략 기본값 따름」. 0/false 는 확정값. */
  quantity_per_trade?: number | null;
  buy_sizing_basis?: WatchBotBuySizingBasis | null;
  buy_sizing_value?: number | null;
  /** A1: 손절 거리(%) — risk_per_trade_pct 사이징에서 주수 환산. */
  risk_stop_loss_pct?: number | null;
  sell_sizing_basis?: WatchBotSellSizingBasis;
  sell_sizing_value?: number;
  signal_timeframe: StrategyTimeframe;
  us_daily_signal_timing?: UsDailySignalTiming;
  position_limit_basis: PositionLimitBasis;
  position_limit_amount?: number | null;
  position_limit_ratio_pct?: number | null;
  /** A5: 일일 손실 서킷 — 당일 시작자산 대비 손실 한도(%). */
  daily_loss_limit_pct?: number | null;
  /** A6: 드로다운 서킷 — 고점 대비 드로다운 한도(%). */
  max_drawdown_limit_pct?: number | null;
  /** A7: 연속 손실 서킷 — N연속 손절 시 신규 진입 중단. */
  consecutive_loss_limit?: number | null;
  /** A3: 동시 보유 종목 수 상한 — 신규 종목 진입만 제한(추가매수는 허용). */
  max_concurrent_positions?: number | null;
  /** R5a: 최소 현금 유보 비율(총자산 대비 %, 0 이상 100 미만). */
  min_cash_reserve_pct?: number | null;
  risk_policy?: WatchBotRiskPolicy;
  /** D2: 표시 통화 절대가 보호 손절가 — 보유 중 이 가격 이하면 강제 청산. */
  protective_stop_price?: number | null;
  /** D2: 표시 통화 절대가 보호 익절가 — 보유 중 이 가격 이상이면 강제 청산. */
  protective_take_profit_price?: number | null;
  /** B2: 브로커 잔류 스톱 사용(진입 시 KIS CNDT_PRIC로 보호스톱 발주, OCO). 기본 false. */
  use_broker_stop?: boolean;
  /** W3: 증권사 손절 슬리피지 여유(%) — 비움/0 이면 지정가 = 트리거. 0~10. */
  broker_stop_slippage_pct?: number | null;
  /** W3: 증권사 추적 상향 갱신(취소→대사 확정→재등록 체인, 정정 TR 미사용). 기본 false. */
  broker_stop_trailing_ratchet?: boolean;
  /** L4: 리밸런싱 주기 — 신규 진입을 주기 첫 사이클로 제한(가치 포트폴리오). */
  rebalance_cadence?: "weekly" | "monthly" | "quarterly" | null;
  /** B1: 주문 가격 유형 — "market"(기본) | "limit"(슬리피지 캡 마케터블 리밋). */
  order_price_type?: "market" | "limit" | null;
  /** B1: limit일 때 시장 대비 최대 슬리피지 캡(%). */
  limit_slippage_cap_pct?: number | null;
  approval_mode?: "manual" | "automatic";
  /** U1: 수동 승인 모드에서도 손절 등 하드 보호 청산은 승인 없이 자동 실행(기본 false). */
  allow_auto_protective_exit?: boolean;
  execution_policy?: WatchBotExecutionPolicy;
  paper_starting_cash: number;
  commission_rate_pct?: number | null;
  tax_rate_pct?: number | null;
  slippage_rate_pct?: number | null;
  dry_run: boolean;
  auto_sell: boolean;
  enabled: boolean;
  cooldown_seconds: number;
  entry_allowed_after_hhmm?: string | null;
  entry_allowed_before_hhmm?: string | null;
  force_exit_at_hhmm?: string | null;
  allow_overnight?: boolean | null;
  market_session?: string | null;
  live_confirmed?: boolean;
  execution_provider?: string;
  execution_profile?: string;
}
