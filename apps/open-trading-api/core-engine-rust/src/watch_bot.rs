//! Watch-bot runtime. P0 workspace checkpoint maintenance is exported separately
//! so journal repair cannot bootstrap jobs or construct a broker client.

use std::cmp::Ordering;
use std::collections::HashMap;
use std::sync::Arc;

use chrono::Utc;
use tokio::task::JoinHandle;

use crate::kis_rest::{Mode, Side};
use crate::state::EngineState;
use crate::strategy;

mod account_equity;
mod analytics;
mod api;
mod approval;
mod broker_stop_intent;
mod control;
mod cost_schedule;
mod cycle;
pub(crate) mod cycle_metrics;
mod decision;
mod evaluation;
mod event_runtime;
mod execution_policy;
pub(crate) use execution_policy::execution_capability_input;
mod execution_quality;
mod execution_types;
mod fill_runtime;
mod fingerprint;
mod fingerprint_builder;
mod protect_rebase;
#[cfg(test)]
mod management_tests;
#[cfg(test)]
mod test_fixtures;
#[cfg(test)]
mod d513_tests;
#[cfg(test)]
mod w134_p2_tests;
#[cfg(test)]
mod job_idempotency_tests;
#[cfg(test)]
mod strategy_snapshot_tests;
#[cfg(test)]
mod u11_f12_job_policy_tests;
#[cfg(test)]
#[path = "watch_bot/r5a_portfolio_risk_tests.rs"]
mod r5a_portfolio_risk_tests;
mod ls_fill_hub;
pub(crate) use ls_fill_hub::{fill_notice_mode, FillNoticeMode};
mod freshness;
mod gateway;
mod gateway_reconcile;
mod gateway_types;
mod helpers;
mod indicator_series;
pub(crate) mod history;
mod ledger;
mod lifecycle;
mod long_horizon;
mod manager_api;
mod market;
mod model;
pub(crate) mod notifier;
mod observation;
mod observation_inputs;
mod order_outcome;
mod order_candle_guard;

/// Shared abort-on-drop handle for background quote/fill source tasks.
pub(super) struct SourceTask {
    pub(super) signature: String,
    handle: JoinHandle<()>,
}

impl SourceTask {
    pub(super) fn new(
        signature: String,
        future: impl std::future::Future<Output = ()> + Send + 'static,
    ) -> Self {
        Self {
            signature,
            handle: tokio::spawn(future),
        }
    }
}

impl Drop for SourceTask {
    fn drop(&mut self) {
        self.handle.abort();
    }
}

/// Shared refresh cadence helper for background source tasks.
pub(super) fn source_refresh_interval(seconds: u64) -> std::time::Duration {
    std::time::Duration::from_secs(seconds)
}

/// Test clock shared with the history cache (`TEST_CANDLE_NOW` scope, else `Utc::now()`).
#[cfg(test)]
pub(crate) fn test_candle_clock() -> chrono::DateTime<chrono::Utc> {
    order_candle_guard::now()
}
#[cfg(test)]
#[path = "watch_bot/continuity_coverage_tests.rs"]
mod continuity_coverage_tests;
mod ownership;
mod persistence;
pub(crate) use persistence::checkpoint_workspace;
mod portfolio_risk;
mod protect_ledger;
mod quote_runtime;
mod realtime_demand;
pub(crate) use realtime_demand::spawn_realtime_demand_export;
mod reconcile;
mod regime_policy;
mod research_feedback;
mod sizing;
mod workspace;

use self::analytics::{
    actual_account_total_equity, build_gateway_account_snapshot, push_benchmark_curve_points,
    push_equity_point, push_fill, push_symbol_curve_points, rebuild_job_performance,
    refresh_dry_run_job_snapshots, seed_job_performance,
};
#[cfg(test)]
use self::analytics::{merge_workspace_account_snapshot, rebase_dry_run_job_for_starting_cash};
pub(crate) use self::api::upsert_error_http_status;
use self::api::{
    build_dashboard_response, build_settings_response, build_stock_detail_response,
    build_upserted_job, normalize_upsert_request,
};
use self::control::{
    apply_job_execution_selection, apply_kill_switch, apply_workspace_settings_request,
    delete_job_from_workspace, prepare_job_run_now, start_job_in_workspace, stop_job_in_workspace,
};
use self::decision::{
    action_label, benchmark_capability_snapshot, desired_order_for_signal, resolve_job_runtime,
    resolved_job_execution_settings, ResolvedJobRuntime,
};
use self::execution_types::{
    JobExecutionCostSettings, JobExecutionSettings, OrderDecision, PendingOrderCandidate,
    PositionSizingSnapshot,
};
use self::gateway::{
    cancel_gateway_broker_stop, fetch_gateway_batch_prices, fetch_gateway_benchmark_prices,
    fetch_gateway_entry_halts, fetch_gateway_orderbook, fetch_gateway_pending,
    gateway_price_is_fresh, watch_bot_orderbook_axis_at, GatewayEntryHaltSnapshot,
};
use self::gateway_types::{
    GatewayActiveVIResponse, GatewayBalanceSummary, GatewayBalanceSummaryResponse,
    GatewayBatchPrice, GatewayHolding, GatewayHoldingsResponse,
    GatewayOrderHistoryOrder, GatewayOrderHistoryResponse, GatewayOrderbook,
    GatewayOrderbooksResponse, GatewayPendingOrder, GatewayPendingResponse,
    GatewayRealtimeStatusResponse, LsFeedPricesResponse,
};
use self::helpers::{
    capture_runtime_state, format_krw,
    is_within_cooldown,
    refresh_runtime_context, runtime_state_transition_messages,
};
#[cfg(test)]
use self::helpers::{should_skip_duplicate_signal, signal_dedup_key,
    is_force_exit_due_at_minutes, is_new_entry_window_open_at_minutes};
use self::ledger::{apply_strategy_fill_to_row, refresh_strategy_row_metrics};
#[cfg(test)]
use self::lifecycle::clear_retryable_block_state;
use self::lifecycle::{
    maybe_clear_retryable_block_state, new_event, now_rfc3339, push_event, record_blocked_attempt,
    set_runtime_checkpoint,
};
use self::market::{
    overseas_order_exchange, persisted_money_matches, resolve_job_money, WatchBotMoney,
};
use self::model::{
    default_buy_sizing_basis, default_execution_profile, default_execution_provider,
    default_paper_starting_cash, default_position_limit_basis, default_quantity_per_trade,
    default_sell_sizing_basis, default_signal_timeframe, default_strategy_kind, default_true,
    WatchBotState,
};
pub use self::model::{
    ApprovalDecisionRequest, ApprovalPolicyAdmissionRequest, JobActionRequest, ProtectRebaseRequest,
    JournalUpsertRequest, KillSwitchRequest, OwnershipAdmissionRequest, UpsertWatchBotJobRequest,
    WatchBotAccountPosition, WatchBotAccountSnapshot, WatchBotApprovalCandidate, WatchBotBlockRecord,
    WatchBotCreateIntentRecord,
    WatchBotDashboardResponse, WatchBotDashboardStockRow, WatchBotEquityPoint,
    WatchBotEffectivePolicyView, WatchBotEquityTailPoint, WatchBotEvent, WatchBotExecutionPlan,
    WatchBotExecutionPolicy,
    WatchBotFill, WatchBotFillFundTax, WatchBotJobConfig, WatchBotJobRuntime, WatchBotJobSummary, WatchBotJournalEntry,
    WatchBotOrderAttempt, WatchBotOrderTimelineEntry, WatchBotOwnedPosition,
    WatchBotOwnershipAdjustment, WatchBotOwnershipDiagnostic, WatchBotOwnershipIssue,
    WatchBotOwnershipLedger, WatchBotPerformanceSummary, WatchBotPersistedJob,
    WatchBotPortfolioAccount, WatchBotPortfolioPosition, WatchBotResearchOutcome,
    WatchBotRiskPolicy, WatchBotRiskUsage, WatchBotRuntimeEventEnvelope,
    WatchBotRuntimeEventRecord, WatchBotStock, WatchBotStockDetailResponse, WatchBotStockRuntime,
    WatchBotWorkspaceFile, WatchBotWorkspaceSettings, WatchBotWorkspaceSettingsResponse,
    WorkspaceSettingsRequest,
};
#[cfg(test)]
use self::persistence::save_workspace_file;
use self::persistence::{
    acquire_workspace_commit, clear_emergency_stop_intent, has_emergency_stop_intent,
    load_all_workspaces, save_emergency_stop_intent, save_workspace_file_or_restore,
    save_workspace_file_or_restore_locked, save_workspace_file_with_head,
};
use self::reconcile::{
    apply_runtime_fill_event, bind_live_order_intent, has_unresolved_live_order_intent,
    mark_live_order_intent_unknown, new_live_order_intent, normalize_account_scope,
    reconcile_live_fill_records, reconcile_unbound_live_order_intents,
};
#[cfg(test)]
use self::sizing::resolve_buy_quantity;
use self::sizing::{
    affordable_quantity_for_cash, apply_cash_delta, build_position_sizing_snapshot,
    build_virtual_position_sizing_snapshot, effective_buy_unit_amount,
    normalize_position_limit_basis, resolve_runtime_price,
};
pub(crate) use self::workspace::normalize_workspace_kind;
use self::workspace::{
    available_workspace_mut, empty_workspace, effective_policy_view, infer_stock_exchange_name, job_summary,
    lookup_stock_name, lookup_watch_stock, merge_stock_runtime_rows,
    migrate_legacy_job_execution_settings, normalize_mode_str,
    replace_workspace_job_if_revision_matches, runtime_key, sanitize_user_id,
    touch_all_workspace_jobs, touch_workspace_job, upsert_workspace_job, workspace_key,
    workspace_unavailable_reason, RuntimeKey,
};
#[cfg(test)]
use self::workspace::{new_job_id, normalize_watch_stocks_with_defaults};

const MAX_EVENTS_PER_JOB: usize = 250;
const MAX_FILLS_PER_JOB: usize = 300;
const MAX_EQUITY_POINTS_PER_JOB: usize = 500;
/// 대시보드 스파크라인용 `equity_tail` 다운샘플 상한(프론트 합의 스펙: 최대 100포인트).
const EQUITY_TAIL_MAX_POINTS: usize = 100;
const DEFAULT_INTERVAL_SECONDS: u64 = 300;
const DEFAULT_COOLDOWN_SECONDS: u64 = 600;
const MIN_INTERVAL_SECONDS: u64 = 30;
const DEFAULT_PAPER_STARTING_CASH: u64 = 100_000_000;
const WATCH_BOT_WORKSPACE_KIND_DRY_RUN: &str = "dry-run";
const WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER: &str = "live-order";

#[derive(Clone)]
struct RuntimeEventIngress {
    sender: tokio::sync::mpsc::Sender<WatchBotRuntimeEventEnvelope>,
    saturations: Arc<std::sync::atomic::AtomicU64>,
}

#[cfg(test)]
#[derive(Clone)]
struct RuntimeEventPublishTestHook {
    saved: Arc<tokio::sync::Notify>,
    release: Arc<tokio::sync::Notify>,
    completed: Arc<tokio::sync::Notify>,
}

#[derive(Clone, Default)]
pub struct WatchBotManager {
    inner: Arc<tokio::sync::Mutex<WatchBotState>>,
    cycle_metrics: Arc<std::sync::Mutex<cycle_metrics::MetricsStore>>,
    tasks: Arc<tokio::sync::Mutex<HashMap<RuntimeKey, JoinHandle<()>>>>,
    event_senders: Arc<tokio::sync::Mutex<HashMap<RuntimeKey, RuntimeEventIngress>>>,
    minute_history: Arc<tokio::sync::Mutex<history::MinuteHistoryByCoordinate>>,
    #[cfg(test)]
    runtime_event_publish_test_hook: Arc<std::sync::Mutex<Option<RuntimeEventPublishTestHook>>>,
}

#[cfg(test)]
mod tests;

#[cfg(test)]
#[path = "watch_bot/equity_pct_stop_tests.rs"]
mod equity_pct_stop_tests;

#[cfg(test)]
#[path = "watch_bot/u7_legacy_activation_tests.rs"]
mod u7_legacy_activation_tests;

#[cfg(test)]
#[path = "watch_bot/w1_safety_tests.rs"]
mod w1_safety_tests;
#[cfg(test)]
#[path = "watch_bot/s2_safety_tests.rs"]
mod s2_safety_tests;

#[cfg(test)]
#[path = "watch_bot/kill_switch_tests.rs"]
mod kill_switch_tests;

#[cfg(test)]
#[path = "watch_bot/w2_cancel_tests.rs"]
mod w2_cancel_tests;

mod effective_policy;
