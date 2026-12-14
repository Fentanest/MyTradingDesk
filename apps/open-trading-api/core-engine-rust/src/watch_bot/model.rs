//! N9-13 persists only the preceding completed scalar summary at a final save.
//! Rings and percentiles are excluded to preserve the delta write budget.
//! N7-F persists quote protection independently of candle-backed display prices.
//! Missing legacy state defaults to degraded; an old close never proves protection.
#[path = "broker_stop.rs"]
pub(super) mod broker_stop;
#[path = "broker_stop_w3.rs"]
pub(super) mod broker_stop_w3;

use std::collections::{BTreeMap, HashMap};

use serde::{Deserialize, Serialize};
use serde_json::Value;

pub(super) fn default_strategy_kind() -> String {
    "template".to_string()
}

pub(super) fn default_true() -> bool {
    true
}

pub(super) fn default_interval_seconds() -> u64 {
    super::DEFAULT_INTERVAL_SECONDS
}

pub(super) fn default_quantity_per_trade() -> u64 {
    1
}

pub(super) fn default_buy_sizing_basis() -> String {
    "fixed_quantity".to_string()
}

pub(super) fn default_sell_sizing_basis() -> String {
    "full".to_string()
}

pub(super) fn default_signal_timeframe() -> String {
    "1d".to_string()
}

pub(super) fn default_execution_provider() -> String {
    String::new()
}

pub(super) fn default_execution_profile() -> String {
    "prod".to_string()
}

pub(super) fn default_position_limit_basis() -> String {
    "evaluation".to_string()
}

pub(super) fn default_cooldown_seconds() -> u64 {
    super::DEFAULT_COOLDOWN_SECONDS
}

pub(super) fn default_paper_starting_cash() -> u64 {
    super::DEFAULT_PAPER_STARTING_CASH
}

pub(super) fn default_runtime_status() -> String {
    "stopped".to_string()
}

pub(super) fn default_workspace_kind() -> String {
    super::WATCH_BOT_WORKSPACE_KIND_DRY_RUN.to_string()
}

pub(super) fn default_money_scale() -> u64 {
    1
}

pub(super) fn default_approval_mode() -> String {
    "manual".to_string()
}

pub(super) fn default_ownership_status() -> String {
    "uninitialized".to_string()
}

pub(super) fn default_ownership_provenance_source() -> String {
    "unknown".to_string()
}

pub(super) fn default_ownership_scope_status() -> String {
    "scope_unknown".to_string()
}

pub(super) fn default_ownership_mismatch_status() -> String {
    "clear".to_string()
}

/// Process-local receipt for the last workspace commit that completed fsync and
/// incremental read-back verification. It is deliberately omitted from JSON:
/// the durable contract remains the base plus content-addressed delta chain.
#[derive(Debug, Clone)]
pub(super) struct WorkspacePersistenceHead {
    pub(super) raw_value: Value,
    pub(super) raw_sha256: String,
    /// SHA-256 of the durable base bytes when there are no deltas, otherwise
    /// the terminal delta record digest. Every append re-derives this value
    /// from all durable bytes before trusting the process-local receipt.
    pub(super) chain_sha256: String,
    pub(super) typed_sha256: String,
    pub(super) delta_records: usize,
}

#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct WatchBotCreateIntentRecord {
    pub client_request_id: String,
    pub job_id: String,
    pub request_digest: String,
    pub created_at: String,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct WatchBotWorkspaceFile {
    #[serde(skip)]
    pub(super) persistence_head: Option<WorkspacePersistenceHead>,
    #[serde(default)]
    pub user_id: String,
    #[serde(default)]
    pub mode: String,
    #[serde(default = "default_workspace_kind")]
    pub workspace_kind: String,
    #[serde(default)]
    pub kill_switch: bool,
    #[serde(default)]
    pub settings: WatchBotWorkspaceSettings,
    #[serde(default)]
    pub updated_at: String,
    /// Monotonic allocator for per-job optimistic-commit revisions. It never
    /// rewinds on deletion, so deleting and recreating an id cannot let an old
    /// evaluation snapshot pass by ABA coincidence.
    #[serde(default)]
    pub job_revision_clock: u64,
    #[serde(default)]
    pub jobs: Vec<WatchBotPersistedJob>,
    /// Durable create-job idempotency ledger keyed by `client_request_id` (24h TTL).
    #[serde(default, skip_serializing_if = "Vec::is_empty")]
    pub create_intents: Vec<WatchBotCreateIntentRecord>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct WatchBotPersistedJob {
    /// Monetary unit of all integer ledger fields in this job. Configured
    /// amounts remain display units; fills/performance use `money_scale`.
    #[serde(default)]
    pub currency: String,
    #[serde(default = "default_money_scale")]
    pub money_scale: u64,
    pub config: WatchBotJobConfig,
    #[serde(default)]
    pub runtime: WatchBotJobRuntime,
    #[serde(default)]
    pub account: WatchBotAccountSnapshot,
    /// Whole broker-account position snapshot returned by the gateway. This is
    /// intentionally separate from `stocks`, which is the strategy watch set
    /// and therefore cannot represent manual or other-job holdings.
    #[serde(default)]
    pub account_positions: Vec<WatchBotAccountPosition>,
    #[serde(default)]
    pub performance: WatchBotPerformanceSummary,
    #[serde(default)]
    pub equity_curve: Vec<WatchBotEquityPoint>,
    #[serde(default)]
    pub symbol_curves: BTreeMap<String, BTreeMap<String, u64>>,
    #[serde(default)]
    pub benchmark_curves: BTreeMap<String, BTreeMap<String, f64>>,
    #[serde(default)]
    pub fills: Vec<WatchBotFill>,
    /// ROAD-EXEC-1 — bounded display fills are not an ownership database. This
    /// checkpoint owns only this job's compacted accounting/runtime state and
    /// the identities of terminal fills already folded into it.
    #[serde(default)]
    pub ownership: WatchBotOwnershipLedger,
    #[serde(default)]
    pub stocks: Vec<WatchBotStockRuntime>,
    #[serde(default)]
    pub events: Vec<WatchBotEvent>,
    /// Durable, per-job event inbox. Live sources append an `accepted` record and
    /// fsync the workspace before graph evaluation. The one job runner changes it
    /// to `processed` in the same atomic save as the resulting ledger/state.
    #[serde(default)]
    pub runtime_events: Vec<WatchBotRuntimeEventRecord>,
    /// ROAD-LOOP-3 — guarded live-order candidates awaiting an explicit human
    /// decision. The signal key is the idempotency boundary across restarts.
    #[serde(default)]
    pub approval_candidates: Vec<WatchBotApprovalCandidate>,
    /// Evidence-backed realised outcomes for TradingAgents memory. Only owned
    /// strategy fills that close a position may create a row.
    #[serde(default)]
    pub research_outcomes: Vec<WatchBotResearchOutcome>,
    /// ROAD-UX-3 — strategy-owned research notes. Screenshot data itself stays
    /// outside the workspace; this ledger preserves bounded references and the
    /// evidence/postmortem text atomically with the job.
    #[serde(default)]
    pub journal_entries: Vec<WatchBotJournalEntry>,
    #[serde(default)]
    pub execution_plans: Vec<WatchBotExecutionPlan>,
    /// ROAD-ALPHA-2 — universe page cursor per authored @ ticker. Persisted so
    /// a restart cannot bias every bounded evaluation back to page zero.
    #[serde(default)]
    pub universe_cursors: BTreeMap<String, usize>,
    /// 유니버스 티커(`@KOSPI` 등)를 펼치기 **전**의 사용자가 적은 종목 목록.
    ///
    /// 사이클은 `config.stocks` 를 펼친 결과로 갈아끼워 평가하는데, 그 상태 그대로
    /// 저장하면 `@KOSPI` 가 사라지고 그 순간의 스크리너 후보 46종이 굳어버린다
    /// (실측 2026-08-18: 사용자가 `@KOSPI` 를 골랐는데 저장본에는 고정 46종만 남고,
    /// 그중 34종이 KOSDAQ 이었다). 저장 직전에 이 값으로 되돌려 **사용자가 적은
    /// 의도**를 보존한다. 디스크에는 나가지 않는다(`skip`).
    #[serde(skip)]
    pub authored_stocks: Option<Vec<WatchBotStock>>,
}

/// Broker/feed-independent cause of one exact graph evaluation.
///
/// `event_at` is the source event time and `received_at` is our ingress time;
/// both must be RFC3339 with an explicit offset. No container-local timezone is
/// consulted. Fill fields are null for quote/session/bar events so an earlier
/// fill can never leak into the next evaluation.
#[derive(Debug, Clone, Default, PartialEq, Serialize, Deserialize)]
pub struct WatchBotRuntimeEventEnvelope {
    pub kind: String,
    #[serde(default)]
    pub provider: String,
    #[serde(default)]
    pub profile: String,
    #[serde(default)]
    pub account: String,
    #[serde(default)]
    pub market: String,
    #[serde(default)]
    pub session: Option<String>,
    #[serde(default)]
    pub symbol: String,
    #[serde(default)]
    pub order_id: Option<String>,
    #[serde(default)]
    pub fill_id: Option<String>,
    #[serde(default)]
    pub side: Option<String>,
    #[serde(default)]
    pub fill_qty: Option<u64>,
    #[serde(default)]
    pub fill_price: Option<f64>,
    #[serde(default)]
    pub event_at: String,
    #[serde(default)]
    pub received_at: String,
    #[serde(default)]
    pub source: String,
    /// Source-specific, broker-independent event payload. Quote events use this
    /// for normalized OHLCV/event-time fields; the graph receives the same keys
    /// as `event.*`. Fill-only fields above remain null for quote events.
    #[serde(default)]
    pub data: BTreeMap<String, Value>,
}

/// Persistent event queue record. `accepted` and retryable `failed` records are
/// replayed after restart; completed records remain as the dedupe ledger.
#[derive(Debug, Clone, Default, PartialEq, Serialize, Deserialize)]
pub struct WatchBotRuntimeEventRecord {
    pub dedupe_key: String,
    pub status: String,
    pub event: WatchBotRuntimeEventEnvelope,
    pub accepted_at: String,
    #[serde(default)]
    pub processed_at: Option<String>,
    #[serde(default)]
    pub attempts: u32,
    #[serde(default)]
    pub last_error: Option<String>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct WatchBotWorkspaceSettings {
    #[serde(default = "default_paper_starting_cash")]
    pub paper_starting_cash: u64,
    // AU-W-COST: no workspace-wide commission/tax/slippage. Their 0.0 default
    // turned "not entered" into an explicit zero for every job; costs now come
    // from the job's user-entered values or the official schedule.
    #[serde(default)]
    pub updated_at: Option<String>,
}

impl Default for WatchBotWorkspaceSettings {
    fn default() -> Self {
        Self {
            paper_starting_cash: default_paper_starting_cash(),
            updated_at: None,
        }
    }
}

#[derive(Debug, Clone, Default, Serialize)]
pub struct WatchBotViGuard {
    pub block_buy_on_vi: bool,
    // Always serialized: a key that appears or disappears becomes a delta
    // Remove, which fails against checkpoints written before the key existed.
    pub vi_block_migrated_from_market_halt: bool,
}

impl<'de> Deserialize<'de> for WatchBotViGuard {
    fn deserialize<D: serde::Deserializer<'de>>(deserializer: D) -> Result<Self, D::Error> {
        #[derive(Deserialize)]
        struct Saved {
            block_buy_on_vi: Option<bool>,
            block_buy_on_market_halt: Option<bool>,
            vi_block_migrated_from_market_halt: Option<bool>,
        }

        let saved = Saved::deserialize(deserializer)?;
        // The canonical key always wins. Checkpoints written by the rollback
        // release carry both keys, and a delta save may update only the
        // canonical key, leaving a stale legacy value behind; following the
        // legacy key here would undo that save on re-read.
        let migrated = saved.block_buy_on_vi.is_none()
            && saved.block_buy_on_market_halt == Some(true);
        Ok(Self {
            block_buy_on_vi: saved.block_buy_on_vi.unwrap_or(migrated),
            // An explicit saved marker wins: the delta log records only changed
            // keys, so a checkpoint may hold the legacy key plus marker=false.
            vi_block_migrated_from_market_halt: saved
                .vi_block_migrated_from_market_halt
                .unwrap_or(migrated),
        })
    }
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct WatchBotJobConfig {
    pub id: String,
    pub name: String,
    #[serde(default)]
    pub strategy_id: String,
    pub strategy_name: String,
    #[serde(default = "default_strategy_kind")]
    pub strategy_kind: String,
    #[serde(default)]
    pub params: BTreeMap<String, Value>,
    #[serde(default)]
    pub builder_state: Option<Value>,
    /// `strategy_id` 참조 작업이 시작·편집 시점에 고정한 전략 YAML 원문(디스크 영속화 전용,
    /// API 응답에는 노출하지 않는다). 실행 중 디스크 파일 변경이 작업에 닿지 않게 한다.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub strategy_snapshot_yaml: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub strategy_snapshot_sha256: Option<String>,
    #[serde(default)]
    pub stocks: Vec<WatchBotStock>,
    #[serde(default = "default_interval_seconds")]
    pub interval_seconds: u64,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub quantity_per_trade: Option<u64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub buy_sizing_basis: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub buy_sizing_value: Option<f64>,
    /// Protective stop distance (% from entry) consumed by `buy_sizing_basis =
    /// "risk_per_trade_pct"`: qty = (equity * risk%) / (entry * stop%). `None`/0
    /// disables risk sizing (the entry is then blocked with a clear reason rather
    /// than silently mis-sizing a live order).
    #[serde(default)]
    pub risk_stop_loss_pct: Option<f64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub risk: Option<serde_json::Map<String, Value>>,
    #[serde(default = "default_sell_sizing_basis")]
    pub sell_sizing_basis: String,
    #[serde(default)]
    pub sell_sizing_value: f64,
    #[serde(default = "default_signal_timeframe")]
    pub signal_timeframe: String,
    /// D513 — US 주식 D/W/M/Y 신호 평가 시점. 필드 없는 기존 잡은 기본값
    /// `after_settlement`(야간 정산 뒤)로 역직렬화된다. 국장 잡에는 영향이 없다.
    #[serde(default)]
    pub us_daily_signal_timing: crate::history_cache::UsDailySignalTiming,
    #[serde(default = "default_position_limit_basis")]
    pub position_limit_basis: String,
    #[serde(default)]
    pub position_limit_amount: Option<u64>,
    #[serde(default)]
    pub position_limit_ratio_pct: Option<f64>,
    // --- Portfolio-level circuit breakers (개선계획 테마 A: A5/A6/A7) ---
    // All optional; `None`/0 = disabled (no behaviour change for existing jobs).
    // When tripped they block *new entries* for the cycle (exits stay allowed so
    // risk can always be reduced). Measured at the strategy/job level.
    /// A5 — halt new entries once the day's loss from the day-start equity
    /// exceeds this % of that equity.
    #[serde(default)]
    pub daily_loss_limit_pct: Option<f64>,
    /// A6 — halt new entries once drawdown from the equity peak exceeds this %.
    #[serde(default)]
    pub max_drawdown_limit_pct: Option<f64>,
    /// A7 — halt new entries after this many consecutive losing closed trades.
    #[serde(default)]
    pub consecutive_loss_limit: Option<u64>,
    /// A3 — cap the number of distinct symbols this strategy may hold at once.
    /// Adding to an existing position is always allowed; opening a *new* symbol
    /// beyond the cap is blocked (keeps a universe scan from opening dozens at
    /// once). `None`/0 = unlimited.
    #[serde(default)]
    pub max_concurrent_positions: Option<u64>,
    /// R5a — 최소 현금 유보 비율(총자산 대비 %, `0 <= x < 100`). `None` = 미설정.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub min_cash_reserve_pct: Option<f64>,
    /// Account/portfolio risk limits introduced after the original per-job
    /// circuit breakers. Kept in one versionable object so the backend, API and
    /// UI consume the same source of truth instead of inventing parallel
    /// calculations.
    #[serde(default)]
    pub risk_policy: WatchBotRiskPolicy,
    /// D2 — absolute protective stop in this job's display currency. When held and the market trades
    /// at/below this, the job force-sells. Populated e.g. from a 2999 report's
    /// `stop_loss`, so the report's risk plan is enforced automatically. `None`/0
    /// = no protective stop.
    #[serde(default)]
    pub protective_stop_price: Option<f64>,
    /// D2 — absolute protective take-profit in this job's display currency. Force-sell at/above this.
    /// Populated e.g. from a report's `price_target`. `None`/0 = none.
    #[serde(default)]
    pub protective_take_profit_price: Option<f64>,
    /// B2 — when true, place a **broker-resident** protective stop (KIS `CNDT_PRIC`)
    /// at `protective_stop_price` on entry, so the stop survives our engine/feed dying
    /// (unlike the soft, per-cycle stop). OCO: cancelled when we exit / on flat.
    /// **Default false** (opt-in): jobs keep the soft stop only — zero behaviour change
    /// and no live-order effect until a funded account verifies it. KIS only for now.
    #[serde(default)]
    pub use_broker_stop: bool,
    /// W3 — broker-stop limit slippage buffer in percent (`None`/0 = limit equals trigger,
    /// the pre-W3 behaviour). Validated finite 0..=10 on save.
    #[serde(default)]
    pub broker_stop_slippage_pct: Option<f64>,
    /// W3 — opt-in monotonic-up broker-stop ratchet via cancel → reconcile → re-register
    /// (never an amend TR). Default false.
    #[serde(default)]
    pub broker_stop_trailing_ratchet: bool,
    /// 신규 실전 매수의 후보 종목 VI 관문. 기본 false(꺼짐).
    #[serde(flatten)]
    pub vi_guard: WatchBotViGuard,
    /// L4 — rebalance cadence (`weekly`/`monthly`/`quarterly`). When set, *new
    /// entries* are only allowed on the first cycle of each period (exits/risk run
    /// every cycle), so a value/quant portfolio rebalances on schedule instead of
    /// churning. `None`/other = continuous (every cycle), the default.
    #[serde(default)]
    pub rebalance_cadence: Option<String>,
    // --- Order execution quality (개선계획 테마 B: B1) ---
    /// `"market"`(기본) or `"limit"`. `"limit"` submits a slippage-capped
    /// marketable limit instead of a market order. `None`/other = market.
    #[serde(default)]
    pub order_price_type: Option<String>,
    /// B1 — for `order_price_type = "limit"`, how far through the market the limit
    /// may be priced (worst-case slippage cap, %). `None` → a conservative default.
    #[serde(default)]
    pub limit_slippage_cap_pct: Option<f64>,
    /// `manual` is the live default. `automatic` is an explicit opt-in and never
    /// bypasses the ordinary risk, liquidity, session, or dedupe gates.
    #[serde(default = "default_approval_mode")]
    pub approval_mode: String,
    #[serde(default)]
    pub allow_auto_protective_exit: bool,
    /// Version 0 means the job predates the safe-default approval contract and
    /// requires an operator admission. New jobs are written at version 1.
    #[serde(default)]
    pub approval_policy_version: u32,
    #[serde(default)]
    pub execution_policy: WatchBotExecutionPolicy,
    #[serde(default = "default_paper_starting_cash")]
    pub paper_starting_cash: u64,
    /// User-entered rates (0 allowed). `None` = official schedule
    /// (`cost_schedule`); slippage `None` = 0.
    #[serde(default)]
    pub commission_rate_pct: Option<f64>,
    #[serde(default)]
    pub tax_rate_pct: Option<f64>,
    #[serde(default)]
    pub slippage_rate_pct: Option<f64>,
    #[serde(default)]
    pub dry_run: bool,
    #[serde(default = "default_true")]
    pub auto_sell: bool,
    #[serde(default)]
    pub enabled: bool,
    #[serde(default = "default_cooldown_seconds")]
    pub cooldown_seconds: u64,
    #[serde(default)]
    pub entry_allowed_after_hhmm: Option<String>,
    #[serde(default)]
    pub entry_allowed_before_hhmm: Option<String>,
    #[serde(default)]
    pub force_exit_at_hhmm: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub allow_overnight: Option<bool>,
    #[serde(default = "default_execution_provider")]
    pub execution_provider: String,
    #[serde(default = "default_execution_profile")]
    pub execution_profile: String,
    /// Explicit quote source axis. Domestic values are J/NX/UN; US values are
    /// daytime/premarket/regular/after. It is never inferred from clock time or
    /// an empty feed because the user's selected session is a data contract.
    #[serde(default)]
    pub market_session: Option<String>,
    /// Concrete beta/alpha benchmark chosen for each `symbol/node_id` at the
    /// activation capability gate. This freezes `auto` meaning in the persisted
    /// execution snapshot.
    #[serde(default)]
    pub benchmark_resolutions: BTreeMap<String, String>,
    #[serde(default)]
    pub created_at: String,
    #[serde(default)]
    pub updated_at: String,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct WatchBotEventSourceStatus {
    #[serde(default)]
    pub status: String,
    #[serde(default)]
    pub message: String,
    #[serde(default)]
    pub updated_at: String,
    #[serde(default)]
    pub reconnects: u64,
    #[serde(default)]
    pub rejected_frames: u64,
    #[serde(default)]
    pub last_rejected_at: Option<String>,
    #[serde(default)]
    pub last_rejected_reason: Option<String>,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct WatchBotJobRuntime {
    #[serde(default)]
    pub buy_halt: Option<WatchBotBuyHalt>,
    #[serde(default)]
    pub max_daily_buys_per_symbol: Option<u64>,
    #[serde(default)]
    pub daily_buy_date: String,
    /// F4: evaluation-owned cursor; first row deferred by the history budget.
    #[serde(default)]
    pub history_next_start: usize,
    /// Microseconds; preceding completed sample persisted at an existing final save.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub last_cycle_metrics: Option<super::cycle_metrics::CycleMetrics>,
    /// 현재 걸려 있는 포트폴리오 서킷 코드(전이 때만 `risk_trip` 알림을 내기 위한 표식).
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub risk_trip_breaker: Option<String>,
    /// One durable observation epoch is issued only when an accepted explicit
    /// start transitions a disabled job to enabled, or once while hydrating an
    /// enabled legacy job. Retries, run-now and kill-switch changes preserve it.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub observation_context: Option<crate::c1_preparation::lifecycle::Context>,
    /// First-valid-trade anchors are fixed for the epoch and owned by the
    /// control/persistence path, not by an evaluation snapshot.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub observation_anchors: Option<crate::c1_preparation::observation::Anchors>,
    /// Hash key to the exact source identity that produced each anchor.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub observation_sources:
        Option<BTreeMap<String, crate::c1_preparation::observation::SourceIdentity>>,
    /// Job-owned bounded history of blocked/rejected order attempts per symbol.
    /// Merged only by the workspace commit path and broker-stop persistence.
    #[serde(default, skip_serializing_if = "BTreeMap::is_empty")]
    pub recent_blocks_by_symbol: BTreeMap<String, Vec<WatchBotBlockRecord>>,
    #[serde(flatten)]
    pub protection: WatchBotProtection,
    /// Workspace-allocated revision of the complete persisted job. Evaluation
    /// snapshots may replace a job only while this exact revision still owns it.
    #[serde(default)]
    pub state_revision: u64,
    #[serde(default = "default_runtime_status")]
    pub status: String,
    #[serde(default)]
    pub last_run_at: Option<String>,
    #[serde(default)]
    pub next_run_at: Option<String>,
    #[serde(default)]
    pub last_error: Option<String>,
    #[serde(default)]
    pub total_cycles: u64,
    #[serde(default)]
    pub total_orders: u64,
    #[serde(default)]
    pub total_dry_runs: u64,
    #[serde(default)]
    pub total_failures: u64,
    #[serde(default)]
    pub last_order_at: Option<String>,
    #[serde(default)]
    pub last_checkpoint_at: Option<String>,
    #[serde(default)]
    pub last_checkpoint_phase: Option<String>,
    #[serde(default)]
    pub last_checkpoint_message: Option<String>,
    #[serde(default)]
    pub recovery_note: Option<String>,
    /// L4 — last rebalance period key already acted on (e.g. "2026-Q2"). New
    /// entries are gated until the period rolls over. `None` = never rebalanced.
    #[serde(default)]
    pub last_rebalance_period: Option<String>,
    /// Independent source health. A quote-source reconnect must not stop the
    /// polling or broker-fill paths owned by the same multi-entrypoint job.
    #[serde(default)]
    pub event_sources: BTreeMap<String, WatchBotEventSourceStatus>,
    /// Backend-computed usage/headroom. The UI renders this snapshot; it does
    /// not recompute broker/account exposure independently.
    #[serde(default)]
    pub risk_usage: WatchBotRiskUsage,
    /// Bounded submission history used by the daily-entry and rolling rejection
    /// breakers. Persisted so a restart cannot reset the breaker.
    #[serde(default)]
    pub order_attempts: Vec<WatchBotOrderAttempt>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct WatchBotProtection {
    #[serde(default = "default_protection_status")]
    pub protection_status: String,
    #[serde(default)]
    pub since: Option<String>,
    #[serde(default)]
    pub last_fresh_quote_at: Option<String>,
    /// Milliseconds since the last observed quote; null when no timestamp exists.
    #[serde(default)]
    pub quote_age: Option<i64>,
    #[serde(default)]
    pub reason: Option<String>,
}

fn default_protection_status() -> String {
    "degraded".into()
}

impl Default for WatchBotProtection {
    fn default() -> Self {
        Self {
            protection_status: default_protection_status(),
            since: None,
            last_fresh_quote_at: None,
            quote_age: None,
            reason: Some("quote_not_observed".into()),
        }
    }
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct WatchBotRiskClassification {
    /// Stable sector label and the source that supplied it. When a sector limit
    /// is enabled both are required; missing provenance fails closed.
    #[serde(default)]
    pub sector: Option<String>,
    #[serde(default)]
    pub sector_source: Option<String>,
    /// Explicit factor buckets (for example `semiconductor`, `usd_exporter`).
    /// These are exposure categories, not numeric model scores.
    #[serde(default)]
    pub factors: Vec<String>,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct WatchBotRiskPolicy {
    /// ROAD-LOOP-1 — immutable research provenance and a conservative sizing
    /// multiplier emitted by the TradingAgents report bridge.  The multiplier
    /// may only reduce a BUY quantity (0 < value <= 1); it never relaxes any
    /// portfolio or broker guard.
    #[serde(default)]
    pub research_run_id: Option<String>,
    #[serde(default)]
    pub research_confidence: Option<String>,
    #[serde(default)]
    pub research_confidence_source: Option<String>,
    #[serde(default)]
    pub research_sizing_multiplier: Option<f64>,
    /// ROAD-ALPHA-1 — persisted regime admission contract. Enabling requires a
    /// concrete source, hysteresis thresholds, cadence, and reduction-only
    /// bull/bear weights.
    #[serde(default)]
    pub regime_source: Option<String>,
    #[serde(default)]
    pub regime_update_every_bars: Option<u64>,
    #[serde(default)]
    pub regime_bull_on_score: Option<f64>,
    #[serde(default)]
    pub regime_bull_off_score: Option<f64>,
    #[serde(default)]
    pub regime_bull_weight: Option<f64>,
    #[serde(default)]
    pub regime_bear_weight: Option<f64>,
    /// ROAD-ALPHA-3 — explicit long-horizon ownership contract. Target/horizon
    /// and deterioration exits are independent of short-term signal noise.
    #[serde(default)]
    pub long_term_thesis: Option<String>,
    #[serde(default)]
    pub long_term_target_price: Option<f64>,
    #[serde(default)]
    pub long_term_horizon_date: Option<String>,
    #[serde(default)]
    pub long_term_fundamental_metric: Option<String>,
    #[serde(default)]
    pub long_term_fundamental_baseline: Option<f64>,
    #[serde(default)]
    pub long_term_max_deterioration_pct: Option<f64>,
    #[serde(default)]
    pub expected_dividend_yield_pct: Option<f64>,
    #[serde(default)]
    pub dividend_tax_rate_pct: Option<f64>,
    /// Target annualised close-to-close realised volatility (%). Disabled when
    /// absent. Enabled policies fail closed on insufficient/zero-variance data.
    #[serde(default)]
    pub volatility_target_annual_pct: Option<f64>,
    #[serde(default)]
    pub volatility_lookback_bars: Option<u64>,
    /// Maximum quantity multiplier after volatility scaling. Values above one
    /// permit controlled leverage; the default normaliser uses 1.0.
    #[serde(default)]
    pub volatility_max_scale: Option<f64>,
    #[serde(default)]
    pub max_account_gross_exposure_pct: Option<f64>,
    #[serde(default)]
    pub max_account_net_exposure_pct: Option<f64>,
    #[serde(default)]
    pub max_symbol_exposure_pct: Option<f64>,
    #[serde(default)]
    pub max_sector_exposure_pct: Option<f64>,
    #[serde(default)]
    pub max_factor_exposure_pct: Option<f64>,
    #[serde(default)]
    pub max_pair_correlation: Option<f64>,
    #[serde(default)]
    pub correlation_lookback_bars: Option<u64>,
    /// Symbol -> classification + provenance. Unknown symbols are not silently
    /// assigned to an `other` bucket when classification limits are enabled.
    #[serde(default)]
    pub classifications: BTreeMap<String, WatchBotRiskClassification>,
    #[serde(default)]
    pub rejection_rate_limit_pct: Option<f64>,
    #[serde(default)]
    pub rejection_window_orders: Option<u64>,
    #[serde(default)]
    pub rejection_min_samples: Option<u64>,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct WatchBotOrderAttempt {
    pub timestamp: String,
    pub side: String,
    /// `accepted`, `rejected`, `unknown`, or `simulated`.
    pub status: String,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct WatchBotApprovalCandidate {
    pub id: String,
    pub signal_key: String,
    pub stock_code: String,
    pub side: String,
    pub proposed_quantity: u64,
    #[serde(default)]
    pub approved_quantity: Option<u64>,
    /// pending | approved | rejected | consumed | superseded
    pub status: String,
    pub guards_passed_at: String,
    #[serde(default)]
    pub decided_at: Option<String>,
    #[serde(default)]
    pub decision_note: Option<String>,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct WatchBotResearchOutcome {
    pub id: String,
    pub research_run_id: String,
    pub ticker: String,
    pub thesis: String,
    pub source: String,
    pub realized_pnl: i64,
    #[serde(default)]
    pub raw_return_pct: Option<f64>,
    pub currency: String,
    #[serde(default)]
    pub opened_at: Option<String>,
    pub closed_at: String,
    #[serde(default)]
    pub holding_seconds: Option<i64>,
    #[serde(default)]
    pub fill_order_id: Option<String>,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct WatchBotExecutionPolicy {
    #[serde(default)]
    pub limit_timeout_seconds: Option<u64>,
    #[serde(default)]
    pub max_cancel_replace: Option<u32>,
    #[serde(default)]
    pub partial_fill_policy: Option<String>,
    /// none | twap | participation
    #[serde(default)]
    pub slicing_mode: Option<String>,
    #[serde(default)]
    pub slice_count: Option<u32>,
    #[serde(default)]
    pub slice_interval_seconds: Option<u64>,
    #[serde(default)]
    pub max_book_participation_pct: Option<f64>,
    /// selected_session | best_explicit; best_explicit compares J and NX and
    /// records the decision evidence before submitting an explicit venue.
    #[serde(default)]
    pub venue_routing: Option<String>,
    /// N6: UN fixed selection; best_explicit requires an allowed fallback.
    #[serde(default)]
    pub fixed_venue: Option<String>,
    #[serde(default)]
    pub fallback_venue: Option<String>,
    /// User-entered venue commission in bp; `None` = the job's commission or
    /// the official venue rate.
    #[serde(default)]
    pub krx_fee_bps: Option<f64>,
    #[serde(default)]
    pub nxt_fee_bps: Option<f64>,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct WatchBotExecutionPlan {
    pub signal_key: String,
    pub stock_code: String,
    pub side: String,
    pub total_quantity: u64,
    pub remaining_quantity: u64,
    pub next_slice: u32,
    pub total_slices: u32,
    pub status: String,
    #[serde(default)]
    pub replace_count: u32,
    #[serde(default)]
    pub root_client_intent_id: Option<String>,
    #[serde(default)]
    pub last_submitted_at: Option<String>,
    #[serde(default)]
    pub selected_venue: Option<String>,
    #[serde(default)]
    pub venue_evidence: Option<String>,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct WatchBotRiskUsage {
    #[serde(default)]
    pub status: String,
    #[serde(default)]
    pub scope: String,
    #[serde(default)]
    pub currency: String,
    #[serde(default)]
    pub equity: u64,
    #[serde(default)]
    pub gross_exposure: u64,
    #[serde(default)]
    pub net_exposure: i64,
    #[serde(default)]
    pub symbol_exposure: BTreeMap<String, u64>,
    #[serde(default)]
    pub sector_exposure: BTreeMap<String, u64>,
    #[serde(default)]
    pub factor_exposure: BTreeMap<String, u64>,
    #[serde(default)]
    pub unclassified_symbols: Vec<String>,
    #[serde(default)]
    pub max_observed_correlation: Option<f64>,
    #[serde(default)]
    pub daily_entry_orders: u64,
    #[serde(default)]
    pub rejection_samples: u64,
    #[serde(default)]
    pub rejection_rate_pct: Option<f64>,
    #[serde(default)]
    pub blocked_reason: Option<String>,
    #[serde(default)]
    pub updated_at: Option<String>,
}

#[derive(Debug, Clone, Default, Deserialize)]
pub struct WatchBotAccountSnapshot {
    #[serde(default)]
    pub source: String,
    #[serde(default)]
    pub basis: String,
    #[serde(default)]
    pub deposit: Option<u64>,
    #[serde(default)]
    pub purchase_amount: Option<u64>,
    #[serde(default)]
    pub eval_amount: Option<u64>,
    #[serde(default)]
    pub total_eval: Option<u64>,
    #[serde(default)]
    pub available_cash: Option<u64>,
    #[serde(default)]
    pub total_equity: Option<u64>,
    #[serde(default)]
    pub updated_at: Option<String>,
    #[serde(default)]
    pub note: Option<String>,
}

// Older persisted snapshots may carry last-known numbers with source=unavailable.
// Keep them readable, but never publish those numbers as current confirmed money.
impl Serialize for WatchBotAccountSnapshot {
    fn serialize<S: serde::Serializer>(&self, serializer: S) -> Result<S::Ok, S::Error> {
        use serde::ser::SerializeStruct;
        let mut record = serializer.serialize_struct("WatchBotAccountSnapshot", 10)?;
        record.serialize_field("source", &self.source)?;
        record.serialize_field("basis", &self.basis)?;
        record.serialize_field("deposit", &self.deposit.filter(|_| self.source != "unavailable"))?;
        record.serialize_field("purchase_amount", &self.purchase_amount.filter(|_| self.source != "unavailable"))?;
        record.serialize_field("eval_amount", &self.eval_amount.filter(|_| self.source != "unavailable"))?;
        record.serialize_field("total_eval", &self.total_eval.filter(|_| self.source != "unavailable"))?;
        record.serialize_field("available_cash", &self.available_cash.filter(|_| self.source != "unavailable"))?;
        record.serialize_field("total_equity", &self.total_equity.filter(|_| self.source != "unavailable"))?;
        record.serialize_field("updated_at", &self.updated_at)?;
        record.serialize_field("note", &self.note)?;
        record.end()
    }
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct WatchBotAccountPosition {
    pub stock_code: String,
    #[serde(default)]
    pub stock_name: String,
    #[serde(default)]
    pub quantity: u64,
    /// None = the broker amount was not available (shown as —, never 0).
    #[serde(default)]
    pub avg_price: Option<u64>,
    #[serde(default)]
    pub current_price: Option<u64>,
    #[serde(default)]
    pub eval_amount: Option<u64>,
}

#[derive(Debug, Clone, Serialize)]
pub struct WatchBotPortfolioAccount {
    pub key: String,
    pub provider: String,
    pub profile: String,
    pub account: String,
    pub currency: String,
    pub money_scale: u64,
    pub stale: bool,
    pub snapshot: WatchBotAccountSnapshot,
}

#[derive(Debug, Clone, Serialize)]
pub struct WatchBotPortfolioPosition {
    pub key: String,
    pub provider: String,
    pub profile: String,
    pub account: String,
    pub currency: String,
    pub money_scale: u64,
    pub stock_code: String,
    pub stock_name: String,
    pub quantity: u64,
    pub avg_price: Option<u64>,
    pub current_price: Option<u64>,
    pub eval_amount: Option<u64>,
    pub stale: bool,
    pub observed_at: Option<String>,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct WatchBotPerformanceSummary {
    #[serde(default)]
    pub initial_capital: u64,
    #[serde(default)]
    pub current_equity: u64,
    #[serde(default)]
    pub cash_balance: u64,
    #[serde(default)]
    pub position_value: u64,
    #[serde(default)]
    pub realized_pnl: i64,
    #[serde(default)]
    pub unrealized_pnl: i64,
    #[serde(default)]
    pub total_pnl: i64,
    #[serde(default)]
    pub total_return_pct: Option<f64>,
    #[serde(default)]
    pub max_drawdown_pct: Option<f64>,
    #[serde(default)]
    pub closed_trades: u64,
    #[serde(default)]
    pub winning_trades: u64,
    #[serde(default)]
    pub losing_trades: u64,
    #[serde(default)]
    pub win_rate_pct: Option<f64>,
    // --- Circuit-breaker tracking (개선계획 테마 A: A5/A6/A7) ---
    // Persisted so breakers survive restarts. Default 0/None = uninitialised,
    // seeded lazily from current equity on the next cycle (no behaviour change).
    /// Equity at the start of the current market trading day (`market_date_key`) (basis for A5).
    #[serde(default)]
    pub day_start_equity: u64,
    /// Market trading date (YYYY-MM-DD) the `day_start_equity` snapshot belongs to.
    #[serde(default)]
    pub day_start_date: Option<String>,
    /// All-time equity peak (basis for A6 drawdown circuit).
    #[serde(default)]
    pub peak_equity: u64,
    /// AU-W-COST-F5: Σ strategy_cost_reserve at this rebuild. The breakers
    /// compare `current_equity - cost_reserve` with `day_start_equity` and
    /// `peak_equity`, which are tracked on that same net basis.
    #[serde(default)]
    pub cost_reserve: u64,
    /// Running count of consecutive losing closed trades (basis for A7).
    #[serde(default)]
    pub consecutive_losses: u64,
    #[serde(default)]
    pub updated_at: Option<String>,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct WatchBotEquityPoint {
    #[serde(default)]
    pub timestamp: String,
    #[serde(default)]
    pub equity: u64,
    #[serde(default)]
    pub cash: u64,
    #[serde(default)]
    pub position_value: u64,
    #[serde(default)]
    pub realized_pnl: i64,
    #[serde(default)]
    pub unrealized_pnl: i64,
    #[serde(default)]
    pub total_pnl: i64,
    #[serde(default)]
    pub return_pct: f64,
    #[serde(default)]
    pub drawdown_pct: f64,
}

/// 대시보드 스파크라인용 다운샘플 equity 포인트.
/// `t`는 `WatchBotEquityPoint.timestamp`와 동일 포맷(RFC3339 문자열)이다.
#[derive(Debug, Clone, PartialEq, Serialize)]
pub struct WatchBotEquityTailPoint {
    pub t: String,
    pub equity: f64,
}

/// One broker-resident stop attempt, owned by its accepted BUY intent.
/// This is not an executed SELL and never changes BUY fill accounting.
#[derive(Debug, Clone, Copy, PartialEq, Eq, Serialize, Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum WatchBotBrokerStopState {
    Pending,
    Submitted,
    Rejected,
    NotSent,
    SubmissionUnknown,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct WatchBotBrokerStopIntent {
    pub id: String,
    pub created_at: String,
    pub quantity: u64,
    pub trigger_price: u64,
    pub limit_price: u64,
    /// Venue used for the registered stop send. Empty on legacy checkpoints.
    #[serde(default)]
    pub venue: String,
    pub state: WatchBotBrokerStopState,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub order_id: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub broker_org_no: Option<String>,
    /// Common public decision/evidence reference only; original bytes stay private.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub response: Option<Value>,
}
impl WatchBotBrokerStopIntent {
    pub fn unresolved(&self) -> bool {
        matches!(self.state, WatchBotBrokerStopState::Pending | WatchBotBrokerStopState::SubmissionUnknown)
    }
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct WatchBotFill {
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub broker_stop_intent: Option<WatchBotBrokerStopIntent>,
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    pub is_broker_stop_ledger: bool,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub parent_stop_order_id: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub cancel_operation_id: Option<String>,
    #[serde(default)]
    pub buy_slot: Option<WatchBotBuySlot>,
    #[serde(default)]
    pub id: String,
    #[serde(default)]
    pub timestamp: String,
    #[serde(default)]
    pub stock_code: String,
    #[serde(default)]
    pub stock_name: String,
    #[serde(default)]
    pub side: String,
    #[serde(default)]
    pub quantity: u64,
    #[serde(default)]
    pub price: u64,
    #[serde(default)]
    pub amount: u64,
    #[serde(default)]
    pub gross_amount: Option<u64>,
    #[serde(default)]
    pub fee_amount: Option<u64>,
    #[serde(default)]
    pub tax_amount: Option<u64>,
    #[serde(default)]
    pub slippage_amount: Option<u64>,
    #[serde(default)]
    pub dry_run: bool,
    /// Broker identity captured before a live submit. These fields bind later
    /// notices to the one job that created the order. `account` may be empty
    /// only when the provider token/profile itself is the account scope.
    #[serde(default)]
    pub provider: String,
    #[serde(default)]
    pub profile: String,
    #[serde(default)]
    pub account: String,
    /// Durable client-side intent written and fsynced before external submit.
    #[serde(default)]
    pub client_intent_id: Option<String>,
    #[serde(default)]
    pub order_id: Option<String>,
    #[serde(default)]
    pub broker_order_bound_at: Option<String>,
    /// Stable strategy signal/root identity carried across bounded
    /// cancel-replace attempts. A replacement is never treated as a new signal.
    #[serde(default)]
    pub signal_key: Option<String>,
    #[serde(default)]
    pub root_client_intent_id: Option<String>,
    #[serde(default)]
    pub order_type: Option<String>,
    #[serde(default)]
    pub venue: Option<String>,
    /// 원주문 응답의 `ord_dvsn`(예: "00" 지정가, "22" 스톱지정가). 구 저장본에는
    /// 없으므로 default 로 읽고, 취소 시 원주문 구분 확인에 쓴다.
    #[serde(default)]
    pub broker_ord_dvsn: Option<String>,
    #[serde(default)]
    pub broker_org_no: Option<String>,
    /// 미장 원주문을 실제로 보낸 세션("daytime"|"pre"|"premarket"|"regular"|"after").
    /// 구 저장본에는 없으며, 없으면 미장 취소를 추측하지 않고 차단한다.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub order_session: Option<String>,
    /// 취소 접수 뒤 브로커 대사가 잔량을 확정하면 남은 수량 재주문 계획을 열어야 함.
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    pub pending_replace_after_cancel: bool,
    #[serde(default)]
    pub cancel_replace_count: u32,
    #[serde(default)]
    pub submitted_quantity: Option<u64>,
    #[serde(default)]
    pub remaining_quantity: Option<u64>,
    #[serde(default)]
    pub reconciliation_status: Option<String>,
    #[serde(default)]
    pub reconciled_at: Option<String>,
    #[serde(default)]
    pub note: Option<String>,
    #[serde(default)]
    pub realized_pnl: Option<i64>,
    #[serde(default)]
    pub position_qty_after: Option<u64>,
    #[serde(default)]
    pub graph_state_updates: BTreeMap<String, Value>,
    /// AU-W-COST-F4: KR ETF/ETN fund income tax on this fill (None = not
    /// applicable: stock, exempt ETF, user-entered tax). F6: a broker
    /// settlement does not clear it (its tax is not known to include it).
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub fund_tax: Option<WatchBotFillFundTax>,
    /// AU-W-COST-F4: fee/tax (commission and transaction taxes) are the
    /// broker's settled amounts; later cycles never put an estimate back over
    /// them. The fund tax stays separate.
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    pub cost_settled: bool,
    /// WTS #33: trade-date-rate estimate of the commission, kept when a later
    /// broker settlement replaces `fee_amount`, so the two can be compared.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub estimated_fee_amount: Option<u64>,
    /// WTS #33: trade-date-rate estimate of the sell tax, kept for comparison
    /// with a later broker settlement.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub estimated_tax_amount: Option<u64>,
    /// WTS #33: the exact reserve this fill added to `strategy_cost_reserve`
    /// when it was folded, so a late settlement can release only that part.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub folded_cost_reserve: Option<u64>,
}

#[derive(Debug, Clone, Default, PartialEq, Serialize, Deserialize)]
pub struct WatchBotFillFundTax {
    /// "holding_period" (보유기간 과세, estimated) | "unknown".
    pub kind: String,
    /// KOFIA 과표기준가 per share on the fill's KST date (decimal text).
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub basis_price: Option<String>,
    /// Sell only: estimated withholding (KRW). None = not computable (the
    /// fill records it as unknown and the breakers hold a bound).
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub estimate: Option<u64>,
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct WatchBotOwnershipAdjustment {
    #[serde(default)]
    pub stock_code: String,
    pub decision: String,
    pub before_quantity: u64,
    pub after_quantity: u64,
    #[serde(default)]
    pub preserved_avg_entry_price: Option<f64>,
    #[serde(default)]
    pub previous_provider: String,
    #[serde(default)]
    pub previous_profile: String,
    #[serde(default)]
    pub previous_account: String,
    #[serde(default)]
    pub next_provider: String,
    #[serde(default)]
    pub next_profile: String,
    #[serde(default)]
    pub next_account: String,
    pub adjusted_at: String,
}

#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
pub struct WatchBotOwnershipDiagnostic {
    /// Lifecycle/operator annotation. Scope integrity and broker quantity
    /// mismatch deliberately use their own tuples below so one axis cannot
    /// erase the other.
    #[serde(default)]
    pub kind: String,
    #[serde(default)]
    pub severity: String,
    #[serde(default)]
    pub message: String,
    #[serde(default = "default_ownership_scope_status")]
    pub scope_status: String,
    #[serde(default)]
    pub scope_kind: String,
    #[serde(default)]
    pub scope_severity: String,
    #[serde(default)]
    pub scope_message: String,
    #[serde(default)]
    pub scope_revision: u64,
    #[serde(default)]
    pub scope_updated_at: Option<String>,
    #[serde(default = "default_ownership_mismatch_status")]
    pub mismatch_status: String,
    #[serde(default)]
    pub mismatch_kind: String,
    #[serde(default)]
    pub mismatch_severity: String,
    #[serde(default)]
    pub mismatch_message: String,
    #[serde(default)]
    pub mismatch_revision: u64,
    #[serde(default)]
    pub mismatch_updated_at: Option<String>,
    #[serde(default)]
    pub job_owned_quantity: u64,
    #[serde(default)]
    pub account_owned_total: Option<u64>,
    #[serde(default)]
    pub broker_quantity: Option<u64>,
    #[serde(default)]
    pub allocation_ambiguous: bool,
    #[serde(default)]
    pub observation_id: Option<String>,
    #[serde(default)]
    pub observation_kind: Option<String>,
    #[serde(default)]
    pub last_observed_at: Option<String>,
    #[serde(default)]
    pub first_suspected_at: Option<String>,
    #[serde(default)]
    pub last_success_observed_at: Option<String>,
    #[serde(default)]
    pub last_terminal_fill_at: Option<String>,
    #[serde(default)]
    pub last_order_reconciled_at: Option<String>,
    #[serde(default)]
    pub consecutive_confirmations: u32,
    #[serde(default)]
    pub revision: u64,
    #[serde(default)]
    pub performance_discontinuity: bool,
    #[serde(default)]
    pub last_operator_adjustment: Option<WatchBotOwnershipAdjustment>,
    /// Append-only non-trade adjustment audit. Active issues are derived from
    /// the independent scope/mismatch axes and never from this history.
    #[serde(default)]
    pub adjustment_history: Vec<WatchBotOwnershipAdjustment>,
    #[serde(default)]
    pub updated_at: Option<String>,
}

impl Default for WatchBotOwnershipDiagnostic {
    fn default() -> Self {
        Self {
            kind: String::new(),
            severity: String::new(),
            message: String::new(),
            scope_status: default_ownership_scope_status(),
            scope_kind: String::new(),
            scope_severity: String::new(),
            scope_message: String::new(),
            scope_revision: 0,
            scope_updated_at: None,
            mismatch_status: default_ownership_mismatch_status(),
            mismatch_kind: String::new(),
            mismatch_severity: String::new(),
            mismatch_message: String::new(),
            mismatch_revision: 0,
            mismatch_updated_at: None,
            job_owned_quantity: 0,
            account_owned_total: None,
            broker_quantity: None,
            allocation_ambiguous: false,
            observation_id: None,
            observation_kind: None,
            last_observed_at: None,
            first_suspected_at: None,
            last_success_observed_at: None,
            last_terminal_fill_at: None,
            last_order_reconciled_at: None,
            consecutive_confirmations: 0,
            revision: 0,
            performance_discontinuity: false,
            last_operator_adjustment: None,
            adjustment_history: Vec::new(),
            updated_at: None,
        }
    }
}

#[derive(Debug, Clone, Default, PartialEq, Serialize, Deserialize)]
pub struct WatchBotOwnershipIssue {
    pub stock_code: String,
    pub kind: String,
    pub severity: String,
    pub status: String,
    pub message: String,
    pub provenance_source: String,
    pub provider: String,
    pub profile: String,
    pub account: String,
    pub job_owned_quantity: u64,
    #[serde(default)]
    pub account_owned_total: Option<u64>,
    #[serde(default)]
    pub broker_quantity: Option<u64>,
    #[serde(default)]
    pub allocation_ambiguous: bool,
    #[serde(default)]
    pub performance_discontinuity: bool,
    #[serde(default)]
    pub last_operator_adjustment: Option<WatchBotOwnershipAdjustment>,
    #[serde(default)]
    pub updated_at: Option<String>,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct WatchBotOwnedPosition {
    pub stock: WatchBotStock,
    /// Accounting state contains terminal owned fills only. Active partial
    /// intents are replayed on top, so their cumulative quantities cannot be
    /// double-counted after a restart.
    pub accounting: WatchBotStockRuntime,
    /// Non-accounting strategy state (graph memory, trailing references,
    /// signal/order diagnostics) survives universe page/filter churn here.
    pub runtime: WatchBotStockRuntime,
    #[serde(default)]
    pub instrument_generation: Option<u32>,
    #[serde(default)]
    pub provider: String,
    #[serde(default)]
    pub profile: String,
    #[serde(default)]
    pub account: String,
    /// Provenance authority is explicit: `fill` and `operator_confirmed` are
    /// authoritative; reserved `config_inferred`, `unknown`, and any future
    /// unrecognized wire value remain fail-closed and have no producer.
    #[serde(default = "default_ownership_provenance_source")]
    pub provenance_source: String,
    #[serde(default)]
    pub diagnostic: WatchBotOwnershipDiagnostic,
    #[serde(default)]
    pub original_venue: Option<String>,
    #[serde(default)]
    pub master_missing: bool,
    #[serde(default)]
    pub updated_at: Option<String>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct WatchBotOwnershipLedger {
    #[serde(default)]
    pub schema_version: u32,
    #[serde(default = "default_ownership_status")]
    pub status: String,
    #[serde(default)]
    pub positions: BTreeMap<String, WatchBotOwnedPosition>,
    #[serde(default)]
    pub performance: WatchBotPerformanceSummary,
    /// Terminal fill ids still present in the bounded display history and
    /// already folded into `positions`. Ids disappear only with the fill row.
    #[serde(default)]
    pub compacted_fill_ids: Vec<String>,
    /// A capped legacy ledger cannot prove which account shares belong to this
    /// job. Each symbol must be explicitly admitted as owned or not-owned.
    #[serde(default)]
    pub ambiguous_symbols: Vec<String>,
    #[serde(default)]
    pub updated_at: Option<String>,
}

impl Default for WatchBotOwnershipLedger {
    fn default() -> Self {
        Self {
            schema_version: 0,
            status: default_ownership_status(),
            positions: BTreeMap::new(),
            performance: WatchBotPerformanceSummary::default(),
            compacted_fill_ids: Vec::new(),
            ambiguous_symbols: Vec::new(),
            updated_at: None,
        }
    }
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct WatchBotStock {
    pub code: String,
    #[serde(default)]
    pub name: String,
    #[serde(default)]
    pub exchange: String,
    #[serde(default)]
    pub exchange_name: String,
    #[serde(default)]
    pub position_limit_amount: Option<u64>,
    #[serde(default)]
    pub position_limit_ratio_pct: Option<f64>,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct WatchBotStockRuntime {
    /// SPL 1.2: independent of the realtime strategy peak and graph state.
    #[serde(default)]
    pub protect: crate::graph_runtime::protection::ProtectState,
    #[serde(default)]
    pub daily_buys: WatchBotDailyBuys,
    #[serde(default)]
    pub protect_rebases: Vec<ProtectRebaseRecord>,
    #[serde(flatten)]
    pub protection: WatchBotProtection,
    pub code: String,
    #[serde(default)]
    pub name: String,
    #[serde(default)]
    pub exchange: String,
    #[serde(default)]
    pub exchange_name: String,
    #[serde(default)]
    pub last_signal_action: Option<String>,
    #[serde(default)]
    pub last_signal_reason: Option<String>,
    #[serde(default)]
    pub last_signal_strength: Option<f64>,
    #[serde(default)]
    pub last_signal_at: Option<String>,
    #[serde(default)]
    pub last_price: Option<f64>,
    #[serde(default)]
    pub holding_qty: Option<u64>,
    #[serde(default)]
    pub holding_eval_amount: Option<u64>,
    #[serde(default)]
    pub holding_purchase_amount: Option<u64>,
    #[serde(default)]
    pub holding_ratio_pct: Option<f64>,
    #[serde(default)]
    pub holding_ratio_basis: Option<String>,
    #[serde(default)]
    pub pending_qty: Option<u64>,
    #[serde(default)]
    pub last_order_action: Option<String>,
    #[serde(default)]
    pub last_order_status: Option<String>,
    #[serde(default)]
    pub last_order_message: Option<String>,
    #[serde(default)]
    pub last_order_id: Option<String>,
    /// B2 — resting broker-resident protective stop order id (KIS ODNO) while a
    /// position is held with `use_broker_stop`. `None` = no broker stop outstanding.
    /// Cancel needs the org no too (KIS KRX_FWDG_ORD_ORGNO), kept alongside.
    #[serde(default)]
    pub broker_stop_order_no: Option<String>,
    #[serde(default)]
    pub broker_stop_org_no: Option<String>,
    /// W3 UI 표시용: 현재 걸려 있는 증권사 손절 조건가·지정가(원장 단위) 및 도출 근거
    /// (`"explicit"` | `"stop_loss"` | `"stop_loss_atr"` | `"trailing_stop"`).
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub broker_stop_trigger_price: Option<u64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub broker_stop_limit_price: Option<u64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub broker_stop_trigger_source: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub broker_stop_protection: Option<broker_stop::State>,
    #[serde(default)]
    pub last_order_at: Option<String>,
    #[serde(default)]
    pub last_attempt_at: Option<String>,
    #[serde(default)]
    pub last_processed_signal_key: Option<String>,
    #[serde(default)]
    pub strategy_qty: Option<u64>,
    #[serde(default)]
    pub strategy_avg_entry_price: Option<f64>,
    #[serde(default)]
    pub strategy_cost_amount: Option<u64>,
    #[serde(default)]
    pub strategy_market_value: Option<u64>,
    #[serde(default)]
    pub strategy_realized_pnl: Option<i64>,
    /// AU-W-COST-F3: conservative upper bound (ledger units) of fill costs that
    /// could not be resolved. Kept apart from realized PnL (unknown is not 0)
    /// and subtracted from equity by the loss breakers.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub strategy_cost_reserve: Option<u64>,
    /// AU-W-COST-F4: KOFIA 과표기준가 at acquisition of the held quantity, in
    /// 1/100 KRW (None = some held share has no known basis).
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub strategy_tax_basis: Option<u64>,
    #[serde(default)]
    pub strategy_unrealized_pnl: Option<i64>,
    #[serde(default)]
    pub strategy_closed_trades: u64,
    #[serde(default)]
    pub strategy_winning_trades: u64,
    #[serde(default)]
    pub strategy_losing_trades: u64,
    #[serde(default)]
    pub curve_base_price: Option<u64>,
    #[serde(default)]
    pub strategy_peak_price: Option<f64>,
    #[serde(default)]
    pub strategy_trough_price: Option<f64>,
    #[serde(default)]
    pub trailing_active: bool,
    #[serde(default)]
    pub trailing_reference_price: Option<f64>,
    #[serde(default)]
    pub current_regime: Option<String>,
    #[serde(default)]
    pub current_regime_score: Option<f64>,
    #[serde(default)]
    pub regime_policy_active: Option<bool>,
    #[serde(default)]
    pub regime_policy_source: Option<String>,
    #[serde(default)]
    pub regime_policy_observed_at: Option<String>,
    #[serde(default)]
    pub long_horizon_status: Option<String>,
    #[serde(default)]
    pub long_horizon_evidence: Option<String>,
    #[serde(default)]
    pub regime_policy_observed_ts: Option<i64>,
    #[serde(default)]
    pub opening_range_high: Option<f64>,
    #[serde(default)]
    pub opening_range_low: Option<f64>,
    #[serde(default)]
    pub opening_range_mid: Option<f64>,
    #[serde(default)]
    pub opening_range_range_pct: Option<f64>,
    #[serde(default)]
    pub graph_state: BTreeMap<String, Value>,
    /// Why the last graph evaluation decided what it did (conditions, operand and
    /// indicator values). Diagnostic only: shown in the stock detail, never copied
    /// into the ownership checkpoint.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub last_explain: Option<crate::graph_runtime::explain::SignalExplain>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct WatchBotEvent {
    pub id: String,
    pub timestamp: String,
    pub level: String,
    pub kind: String,
    #[serde(default)]
    pub stock_code: Option<String>,
    #[serde(default)]
    pub stock_name: Option<String>,
    #[serde(default)]
    pub action: Option<String>,
    pub message: String,
    #[serde(default)]
    pub dry_run: bool,
    #[serde(default)]
    pub order_id: Option<String>,
    /// 프로세스 단조 증가 숫자 순번(D541). 레거시 이벤트는 `None`(알림 기선 이전).
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub seq: Option<u64>,
    /// 정형 알림 분류 7종: order_filled·order_rejected·protective_exit·risk_trip·buy_halt·kill_switch·system_error.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub alert_kind: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub job_id: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub job_name: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub price: Option<f64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub quantity: Option<u64>,
    /// 새로 만든 이벤트: 저장(커밋) 시점에 순번을 받는다. 디스크에서 읽은 이벤트는 항상 false.
    #[serde(skip)]
    pub(super) needs_seq: bool,
    /// 같은 이벤트의 로컬 사본·저장본을 짝짓는 메모리 전용 표식(0 = 없음).
    #[serde(skip)]
    pub(super) pending_token: u64,
}

/// 요청 DTO 전용: 최상위 오타 키는 `deny_unknown_fields` 로 거절한다. 영속 `WatchBotJobConfig` 와
/// 공용인 중첩 타입은 레거시 키 호환 때문에 엄격화하지 않고 `from_strict_json` 이 따로 검사한다.
#[derive(Debug, Clone, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct UpsertWatchBotJobRequest {
    #[serde(default)]
    pub user_id: String,
    #[serde(default)]
    pub mode: String,
    #[serde(default = "default_workspace_kind")]
    pub workspace_kind: String,
    #[serde(default)]
    pub id: String,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub client_request_id: Option<String>,
    pub name: String,
    #[serde(default)]
    pub strategy_id: String,
    pub strategy_name: String,
    #[serde(default = "default_strategy_kind")]
    pub strategy_kind: String,
    #[serde(default)]
    pub params: BTreeMap<String, Value>,
    #[serde(default)]
    pub builder_state: Option<Value>,
    #[serde(default)]
    pub stocks: Vec<WatchBotStock>,
    #[serde(default = "default_interval_seconds")]
    pub interval_seconds: u64,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub quantity_per_trade: Option<u64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub buy_sizing_basis: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub buy_sizing_value: Option<f64>,
    /// Protective stop distance (% from entry) consumed by `buy_sizing_basis =
    /// "risk_per_trade_pct"`: qty = (equity * risk%) / (entry * stop%). `None`/0
    /// disables risk sizing (the entry is then blocked with a clear reason rather
    /// than silently mis-sizing a live order).
    #[serde(default)]
    pub risk_stop_loss_pct: Option<f64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub risk: Option<serde_json::Map<String, Value>>,
    #[serde(default = "default_sell_sizing_basis")]
    pub sell_sizing_basis: String,
    #[serde(default)]
    pub sell_sizing_value: f64,
    #[serde(default = "default_signal_timeframe")]
    pub signal_timeframe: String,
    /// D513: `after_settlement`(기본) | `at_market_close`. 그 외 문자열은
    /// api 검증에서 HTTP 400으로 거부한다(조용한 기본값 치환 금지).
    #[serde(default)]
    pub us_daily_signal_timing: Option<String>,
    #[serde(default = "default_position_limit_basis")]
    pub position_limit_basis: String,
    #[serde(default)]
    pub position_limit_amount: Option<u64>,
    #[serde(default)]
    pub position_limit_ratio_pct: Option<f64>,
    // --- Portfolio-level circuit breakers (개선계획 테마 A: A5/A6/A7) ---
    // All optional; `None`/0 = disabled (no behaviour change for existing jobs).
    // When tripped they block *new entries* for the cycle (exits stay allowed so
    // risk can always be reduced). Measured at the strategy/job level.
    /// A5 — halt new entries once the day's loss from the day-start equity
    /// exceeds this % of that equity.
    #[serde(default)]
    pub daily_loss_limit_pct: Option<f64>,
    /// A6 — halt new entries once drawdown from the equity peak exceeds this %.
    #[serde(default)]
    pub max_drawdown_limit_pct: Option<f64>,
    /// A7 — halt new entries after this many consecutive losing closed trades.
    #[serde(default)]
    pub consecutive_loss_limit: Option<u64>,
    /// A3 — cap the number of distinct symbols this strategy may hold at once.
    /// Adding to an existing position is always allowed; opening a *new* symbol
    /// beyond the cap is blocked (keeps a universe scan from opening dozens at
    /// once). `None`/0 = unlimited.
    #[serde(default)]
    pub max_concurrent_positions: Option<u64>,
    /// R5a — 최소 현금 유보 비율(총자산 대비 %, `0 <= x < 100`). `None` = 미설정.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub min_cash_reserve_pct: Option<f64>,
    #[serde(default)]
    pub risk_policy: WatchBotRiskPolicy,
    /// D2 — absolute protective stop in this job's display currency. When held and the market trades
    /// at/below this, the job force-sells. Populated e.g. from a 2999 report's
    /// `stop_loss`, so the report's risk plan is enforced automatically. `None`/0
    /// = no protective stop.
    #[serde(default)]
    pub protective_stop_price: Option<f64>,
    /// D2 — absolute protective take-profit in this job's display currency. Force-sell at/above this.
    /// Populated e.g. from a report's `price_target`. `None`/0 = none.
    #[serde(default)]
    pub protective_take_profit_price: Option<f64>,
    /// B2 — when true, place a **broker-resident** protective stop (KIS `CNDT_PRIC`)
    /// at `protective_stop_price` on entry, so the stop survives our engine/feed dying
    /// (unlike the soft, per-cycle stop). OCO: cancelled when we exit / on flat.
    /// **Default false** (opt-in): jobs keep the soft stop only — zero behaviour change
    /// and no live-order effect until a funded account verifies it. KIS only for now.
    #[serde(default)]
    pub use_broker_stop: bool,
    /// W3 — broker-stop limit slippage buffer in percent (`None`/0 = limit equals trigger,
    /// the pre-W3 behaviour). Validated finite 0..=10 on save.
    #[serde(default)]
    pub broker_stop_slippage_pct: Option<f64>,
    /// W3 — opt-in monotonic-up broker-stop ratchet via cancel → reconcile → re-register
    /// (never an amend TR). Default false.
    #[serde(default)]
    pub broker_stop_trailing_ratchet: bool,
    #[serde(default)]
    pub block_buy_on_vi: Option<bool>,
    #[serde(default, skip_serializing)]
    pub block_buy_on_market_halt: Option<bool>,
    /// L4 — rebalance cadence (`weekly`/`monthly`/`quarterly`). When set, *new
    /// entries* are only allowed on the first cycle of each period (exits/risk run
    /// every cycle), so a value/quant portfolio rebalances on schedule instead of
    /// churning. `None`/other = continuous (every cycle), the default.
    #[serde(default)]
    pub rebalance_cadence: Option<String>,
    // --- Order execution quality (개선계획 테마 B: B1) ---
    /// `"market"`(기본) or `"limit"`. `"limit"` submits a slippage-capped
    /// marketable limit instead of a market order. `None`/other = market.
    #[serde(default)]
    pub order_price_type: Option<String>,
    /// B1 — for `order_price_type = "limit"`, how far through the market the limit
    /// may be priced (worst-case slippage cap, %). `None` → a conservative default.
    #[serde(default)]
    pub limit_slippage_cap_pct: Option<f64>,
    #[serde(default = "default_approval_mode")]
    pub approval_mode: String,
    #[serde(default)]
    pub allow_auto_protective_exit: bool,
    #[serde(default)]
    pub execution_policy: WatchBotExecutionPolicy,
    #[serde(default = "default_paper_starting_cash")]
    pub paper_starting_cash: u64,
    #[serde(default)]
    pub commission_rate_pct: Option<f64>,
    #[serde(default)]
    pub tax_rate_pct: Option<f64>,
    #[serde(default)]
    pub slippage_rate_pct: Option<f64>,
    #[serde(default)]
    pub dry_run: bool,
    #[serde(default = "default_true")]
    pub auto_sell: bool,
    #[serde(default)]
    pub enabled: bool,
    #[serde(default = "default_cooldown_seconds")]
    pub cooldown_seconds: u64,
    #[serde(default)]
    pub entry_allowed_after_hhmm: Option<String>,
    #[serde(default)]
    pub entry_allowed_before_hhmm: Option<String>,
    #[serde(default)]
    pub force_exit_at_hhmm: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub allow_overnight: Option<bool>,
    #[serde(default = "default_execution_provider")]
    pub execution_provider: String,
    #[serde(default = "default_execution_profile")]
    pub execution_profile: String,
    #[serde(default)]
    pub market_session: Option<String>,
    #[serde(default)]
    pub live_confirmed: bool,
}

fn unknown_keys_of<T: serde::de::DeserializeOwned + Serialize>(
    path: &str,
    input: &Value,
) -> Result<(), String> {
    let Some(object) = input.as_object() else { return Ok(()) };
    let parsed: T = serde_json::from_value(input.clone()).map_err(|e| format!("{path}: {e}"))?;
    let known = serde_json::to_value(&parsed).map_err(|e| e.to_string())?;
    let known = known.as_object();
    for key in object.keys() {
        // 세 중첩 타입에는 `skip_serializing_if` 가 없어 정상 키는 null 이어도 재직렬화에 남는다.
        if known.is_some_and(|k| k.contains_key(key)) { continue; }
        return Err(format!("알 수 없는 필드: {path}.{key}"));
    }
    Ok(())
}

impl UpsertWatchBotJobRequest {
    /// 최상위(`deny_unknown_fields`)와 중첩 `risk_policy`·`execution_policy`·`stocks[]` 의
    /// 알 수 없는 키를 모두 거절하며 역직렬화한다. 영속 `WatchBotJobConfig` 로드는 영향받지 않는다.
    pub fn from_strict_json(value: Value) -> Result<Self, String> {
        unknown_keys_of::<WatchBotRiskPolicy>("risk_policy", &value["risk_policy"])?;
        unknown_keys_of::<WatchBotExecutionPolicy>("execution_policy", &value["execution_policy"])?;
        if let Some(stocks) = value["stocks"].as_array() {
            for (i, stock) in stocks.iter().enumerate() {
                unknown_keys_of::<WatchBotStock>(&format!("stocks[{i}]"), stock)?;
            }
        }
        serde_json::from_value(value).map_err(|e| e.to_string())
    }
}

#[derive(Debug, Clone, Deserialize)]
pub struct JobActionRequest {
    #[serde(default)]
    pub user_id: String,
    #[serde(default)]
    pub mode: String,
    #[serde(default = "default_workspace_kind")]
    pub workspace_kind: String,
    #[serde(default)]
    pub live_confirmed: bool,
    #[serde(default = "default_execution_provider")]
    pub execution_provider: String,
    #[serde(default = "default_execution_profile")]
    pub execution_profile: String,
}

#[derive(Debug, Clone, Deserialize)]
pub struct ApprovalDecisionRequest {
    #[serde(default)]
    pub user_id: String,
    #[serde(default)]
    pub mode: String,
    #[serde(default = "default_workspace_kind")]
    pub workspace_kind: String,
    pub decision: String,
    #[serde(default)]
    pub quantity: Option<u64>,
    #[serde(default)]
    pub note: Option<String>,
}

#[derive(Debug, Clone, Deserialize)]
pub struct ApprovalPolicyAdmissionRequest {
    #[serde(default)]
    pub user_id: String,
    #[serde(default)]
    pub mode: String,
    #[serde(default = "default_workspace_kind")]
    pub workspace_kind: String,
    /// `automatic` preserves the pre-policy live behavior; `manual` adopts the
    /// new explicit per-order approval queue.
    pub approval_mode: String,
}

#[derive(Debug, Clone, Deserialize)]
pub struct OwnershipAdmissionRequest {
    #[serde(default)]
    pub user_id: String,
    #[serde(default)]
    pub mode: String,
    #[serde(default = "default_workspace_kind")]
    pub workspace_kind: String,
    pub decision: String,
    #[serde(default)]
    pub quantity: Option<u64>,
    /// Display-currency price (KRW or USD), converted at the ledger boundary.
    #[serde(default)]
    pub avg_entry_price: Option<f64>,
    /// The operator explicitly confirms the server-resolved execution scope.
    #[serde(default)]
    pub confirm_scope: bool,
    #[serde(default)]
    pub execution_provider: Option<String>,
    #[serde(default)]
    pub execution_profile: Option<String>,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize, PartialEq)]
pub struct WatchBotJournalEntry {
    pub id: String,
    pub stock_code: String,
    pub strategy_id: String,
    #[serde(default)]
    pub compared_strategy_ids: Vec<String>,
    pub thesis: String,
    #[serde(default)]
    pub evidence: Vec<String>,
    #[serde(default)]
    pub screenshot_refs: Vec<String>,
    #[serde(default)]
    pub postmortem: String,
    pub created_at: String,
    pub updated_at: String,
}

#[derive(Debug, Clone, Default, Deserialize)]
pub struct JournalUpsertRequest {
    #[serde(default)]
    pub user_id: String,
    #[serde(default)]
    pub mode: String,
    #[serde(default = "default_workspace_kind")]
    pub workspace_kind: String,
    #[serde(default)]
    pub id: String,
    pub stock_code: String,
    #[serde(default)]
    pub strategy_id: String,
    #[serde(default)]
    pub compared_strategy_ids: Vec<String>,
    #[serde(default)]
    pub thesis: String,
    #[serde(default)]
    pub evidence: Vec<String>,
    #[serde(default)]
    pub screenshot_refs: Vec<String>,
    #[serde(default)]
    pub postmortem: String,
}

#[derive(Debug, Clone, Deserialize)]
pub struct KillSwitchRequest {
    #[serde(default)]
    pub user_id: String,
    #[serde(default)]
    pub mode: String,
    #[serde(default = "default_workspace_kind")]
    pub workspace_kind: String,
    pub enabled: bool,
}

#[derive(Debug, Clone, Deserialize)]
pub struct WorkspaceSettingsRequest {
    #[serde(default)]
    pub user_id: String,
    #[serde(default)]
    pub mode: String,
    #[serde(default = "default_workspace_kind")]
    pub workspace_kind: String,
    #[serde(default)]
    pub paper_starting_cash: Option<u64>,
}

#[derive(Debug, Clone, Serialize)]
pub struct WatchBotDashboardResponse {
    pub user_id: String,
    pub mode: String,
    pub workspace_kind: String,
    /// Aggregate monetary domain. `MIXED` means job totals were deliberately
    /// not added together because KRW and USD jobs coexist in the workspace.
    pub currency: String,
    pub money_scale: u64,
    pub kill_switch: bool,
    pub settings: WatchBotWorkspaceSettings,
    pub account: WatchBotAccountSnapshot,
    /// Account/provider identities are preserved; unlike `account`, these rows
    /// are never summed across currencies or duplicated across jobs that share
    /// the same broker account.
    pub account_sources: Vec<WatchBotPortfolioAccount>,
    pub portfolio_positions: Vec<WatchBotPortfolioPosition>,
    pub performance: WatchBotPerformanceSummary,
    /// 워크스페이스 집계 스파크라인용 equity 곡선(잡별 forward-fill 합산 후 최대 100포인트).
    pub equity_tail: Vec<WatchBotEquityTailPoint>,
    pub jobs: Vec<WatchBotJobSummary>,
    pub stocks: Vec<WatchBotDashboardStockRow>,
    /// 최근 알림 이벤트 30건, `(seq, timestamp)` 내림차순. 숫자 순번이 없는 레거시 이벤트는 제외한다.
    pub recent_events: Vec<WatchBotEvent>,
}

#[derive(Debug, Clone, Serialize)]
pub struct WatchBotJobSummary {
    #[serde(flatten)]
    pub protection: WatchBotProtection,
    pub currency: String,
    pub money_scale: u64,
    pub id: String,
    pub name: String,
    pub strategy_id: String,
    pub strategy_name: String,
    pub strategy_kind: String,
    /// 고정된 전략 스냅샷의 SHA-256(본문 YAML은 노출하지 않는다).
    #[serde(skip_serializing_if = "Option::is_none")]
    pub strategy_snapshot_sha256: Option<String>,
    pub strategy_description: Option<String>,
    pub strategy_tags: Vec<String>,
    pub strategy_params: BTreeMap<String, Value>,
    pub enabled: bool,
    pub dry_run: bool,
    pub auto_sell: bool,
    pub interval_seconds: u64,
    /// SPL-S8-UI: the job's own request values. `None` = 「전략 기본값 따름」
    /// (omitted); the effective value/source lives in `effective_policy`.
    pub quantity_per_trade: Option<u64>,
    pub buy_sizing_basis: Option<String>,
    pub buy_sizing_value: Option<f64>,
    pub sell_sizing_basis: String,
    pub sell_sizing_value: f64,
    pub signal_timeframe: String,
    /// D513 — US 일봉 신호 시점. 요약 카드가 읽기 전용으로 표시한다.
    pub us_daily_signal_timing: crate::history_cache::UsDailySignalTiming,
    pub position_limit_basis: String,
    pub position_limit_amount: Option<u64>,
    pub position_limit_ratio_pct: Option<f64>,
    pub stock_limit_amount_count: usize,
    pub stock_limit_ratio_count: usize,
    pub stock_limit_ratio_enabled: bool,
    // --- 리스크 한도 (개선계획 테마 F1: 통합 리스크 대시보드) ---
    // config에서 그대로 노출 — 프론트가 performance의 추적값(consecutive_losses /
    // peak_equity / day_start_equity)과 대비해 서킷 여유(headroom)를 보여준다.
    #[serde(default)]
    pub daily_loss_limit_pct: Option<f64>,
    #[serde(default)]
    pub max_drawdown_limit_pct: Option<f64>,
    #[serde(default)]
    pub consecutive_loss_limit: Option<u64>,
    #[serde(default)]
    pub max_concurrent_positions: Option<u64>,
    /// R5a — 최소 현금 유보 비율(총자산 대비 %, `0 <= x < 100`). `None` = 미설정.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub min_cash_reserve_pct: Option<f64>,
    #[serde(default)]
    pub risk_policy: WatchBotRiskPolicy,
    #[serde(default)]
    pub risk_usage: WatchBotRiskUsage,
    pub approval_mode: String,
    #[serde(default)]
    pub allow_auto_protective_exit: bool,
    pub approval_policy_version: u32,
    pub approval_policy_status: String,
    pub execution_policy: WatchBotExecutionPolicy,
    pub approval_candidates: Vec<WatchBotApprovalCandidate>,
    pub ownership_status: String,
    pub ownership_ambiguous_symbols: Vec<String>,
    #[serde(default)]
    pub ownership_issues: Vec<WatchBotOwnershipIssue>,
    #[serde(default)]
    pub ownership_adjustment_history: Vec<WatchBotOwnershipAdjustment>,
    #[serde(default)]
    pub protective_stop_price: Option<f64>,
    #[serde(default)]
    pub protective_take_profit_price: Option<f64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub buy_halt: Option<WatchBotBuyHalt>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub last_cycle_metrics: Option<super::cycle_metrics::CycleMetrics>,
    pub status: String,
    pub last_run_at: Option<String>,
    pub next_run_at: Option<String>,
    pub last_error: Option<String>,
    pub last_checkpoint_at: Option<String>,
    pub last_checkpoint_phase: Option<String>,
    pub last_checkpoint_message: Option<String>,
    pub recovery_note: Option<String>,
    pub stock_count: usize,
    pub total_cycles: u64,
    pub total_orders: u64,
    pub total_failures: u64,
    pub paper_starting_cash: Option<u64>,
    pub commission_rate_pct: Option<f64>,
    pub tax_rate_pct: Option<f64>,
    pub slippage_rate_pct: Option<f64>,
    pub entry_allowed_after_hhmm: Option<String>,
    pub entry_allowed_before_hhmm: Option<String>,
    pub force_exit_at_hhmm: Option<String>,
    pub allow_overnight: Option<bool>,
    /// SPL-S8-UI: server-resolved effective policy (job request first, YAML
    /// defaults second). Filled where the strategy document can be loaded.
    pub effective_policy: Option<WatchBotEffectivePolicyView>,
    pub execution_provider: String,
    pub execution_profile: String,
    pub market_session: Option<String>,
    pub benchmark_resolutions: BTreeMap<String, String>,
    pub event_sources: BTreeMap<String, WatchBotEventSourceStatus>,
    pub account: WatchBotAccountSnapshot,
    pub performance: WatchBotPerformanceSummary,
    /// 스파크라인용 equity 곡선 다운샘플(균등 간격 최대 100포인트, 마지막 포인트 항상 포함).
    pub equity_tail: Vec<WatchBotEquityTailPoint>,
}

/// SPL-S8-UI: values come from `effective_policy::resolve`; the screen only
/// displays them. `sources` keys: allow_overnight, entry_allowed_after_hhmm,
/// entry_allowed_before_hhmm, force_exit_at_hhmm, buy_sizing. Values:
/// request | risk | watch_bot | position_sizing | default.
#[derive(Debug, Clone, Default, Serialize)]
pub struct WatchBotEffectivePolicyView {
    pub allow_overnight: bool,
    pub entry_allowed_after_hhmm: Option<String>,
    pub entry_allowed_before_hhmm: Option<String>,
    pub force_exit_at_hhmm: Option<String>,
    pub buy_sizing_basis: Option<String>,
    pub buy_sizing_value: Option<f64>,
    /// 전략 YAML `position_sizing` 원본(작업이 덮어써도 그대로). 없으면 생략.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub strategy_buy_sizing_basis: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub strategy_buy_sizing_value: Option<f64>,
    /// 작업 사이징이 전략 YAML `position_sizing` 을 덮어쓰는 중이면 true.
    #[serde(default)]
    pub sizing_overridden_by_job: bool,
    /// 전략 `risk.stop_loss` 가 켜져 있을 때의 기준(`entry_pct` | `equity_pct`)과 비율.
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub stop_loss_basis: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub stop_loss_pct: Option<f64>,
    /// R5a: D540 보수적 병합 결과(YAML ↔ 작업). 출처는 `sources`(`risk`/`request`/`merged_conservative`).
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub max_open_positions: Option<u64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub daily_loss_limit_pct: Option<f64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub max_drawdown_limit_pct: Option<f64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub min_cash_reserve_pct: Option<f64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub volatility_target_annual_pct: Option<f64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub volatility_lookback_bars: Option<u64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub volatility_max_scale: Option<f64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub strategy_volatility_lookback_bars: Option<u64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub job_volatility_lookback_bars: Option<u64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub strategy_atr_period: Option<u64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub strategy_atr_multiplier: Option<f64>,
    pub sources: BTreeMap<String, String>,
    pub error: Option<String>,
}

#[derive(Debug, Clone, Serialize)]
pub struct WatchBotWorkspaceSettingsResponse {
    pub user_id: String,
    pub mode: String,
    pub workspace_kind: String,
    pub settings: WatchBotWorkspaceSettings,
}

#[derive(Debug, Clone, Serialize)]
pub struct WatchBotDashboardStockRow {
    pub currency: String,
    pub money_scale: u64,
    pub job_id: String,
    pub job_name: String,
    pub code: String,
    pub name: String,
    pub last_signal_action: Option<String>,
    pub last_signal_reason: Option<String>,
    // S4 — 대시보드 감시 종목 보드의 "신호 시각순" 정렬·신호 강도 배지·손익 열/
    // "손익순" 정렬용 (§2-1-5). 잡 상세 종목 탭과 동일한 runtime 필드를 그대로 노출.
    pub last_signal_strength: Option<f64>,
    pub last_signal_at: Option<String>,
    pub strategy_unrealized_pnl: Option<i64>,
    pub last_price: Option<f64>,
    pub holding_qty: Option<u64>,
    pub strategy_qty: Option<u64>,
    pub pending_qty: Option<u64>,
    pub last_order_status: Option<String>,
    pub last_order_at: Option<String>,
    pub strategy_peak_price: Option<f64>,
    pub strategy_trough_price: Option<f64>,
    pub trailing_active: bool,
    pub trailing_reference_price: Option<f64>,
    pub current_regime: Option<String>,
    pub current_regime_score: Option<f64>,
    pub opening_range_high: Option<f64>,
    pub opening_range_low: Option<f64>,
}

pub(super) fn json_param_u64(params: &BTreeMap<String, Value>, key: &str, default: u64) -> u64 {
    params
        .get(key)
        .and_then(|value| match value {
            Value::Number(number) => number
                .as_u64()
                .or_else(|| number.as_i64().and_then(|raw| u64::try_from(raw).ok())),
            Value::String(text) => text.trim().parse::<u64>().ok(),
            _ => None,
        })
        .unwrap_or(default)
}

pub(super) fn json_param_f64(params: &BTreeMap<String, Value>, key: &str, default: f64) -> f64 {
    params
        .get(key)
        .and_then(|value| match value {
            Value::Number(number) => number.as_f64(),
            Value::String(text) => text.trim().parse::<f64>().ok(),
            _ => None,
        })
        .unwrap_or(default)
}

pub(super) fn builder_state_indicator_params(
    builder_state: Option<&Value>,
    alias: &str,
) -> Option<BTreeMap<String, Value>> {
    let indicators = builder_state
        .and_then(|value| value.get("indicators"))
        .and_then(Value::as_array)?;
    let indicator = indicators.iter().find(|indicator| {
        indicator
            .get("alias")
            .and_then(Value::as_str)
            .map(|value| value.eq_ignore_ascii_case(alias))
            .unwrap_or(false)
    })?;
    let params = indicator.get("params")?.as_object()?;
    let mut out = BTreeMap::new();
    for (key, value) in params {
        out.insert(key.clone(), value.clone());
    }
    Some(out)
}

#[derive(Debug, Clone, Serialize)]
pub struct WatchBotOrderTimelineEntry {
    pub id: String,
    pub timestamp: String,
    /// intent | broker_submit | reconciliation | broker_event
    pub phase: String,
    pub status: String,
    pub source: String,
    pub side: String,
    pub quantity: u64,
    pub remaining_quantity: Option<u64>,
    pub client_intent_id: Option<String>,
    pub order_id: Option<String>,
    pub provider: String,
    pub profile: String,
    pub account: String,
    pub message: Option<String>,
}

#[derive(Debug, Clone, Serialize)]
pub struct WatchBotStockDetailResponse {
    pub user_id: String,
    pub mode: String,
    pub workspace_kind: String,
    pub job_id: String,
    pub job_name: String,
    pub strategy_id: String,
    pub strategy_name: String,
    pub signal_timeframe: String,
    pub us_daily_signal_timing: crate::history_cache::UsDailySignalTiming,
    pub market_session: Option<String>,
    pub commission_rate_pct: Option<f64>,
    pub tax_rate_pct: Option<f64>,
    pub slippage_rate_pct: Option<f64>,
    pub currency: String,
    pub money_scale: u64,
    pub stock: WatchBotStockRuntime,
    pub performance: WatchBotPerformanceSummary,
    pub ownership_issues: Vec<WatchBotOwnershipIssue>,
    pub ownership_adjustment_history: Vec<WatchBotOwnershipAdjustment>,
    pub fills: Vec<WatchBotFill>,
    /// Backend-owned, identity-linked audit sequence. The frontend only renders
    /// this ordering and never reconstructs broker state from prose events.
    pub order_timeline: Vec<WatchBotOrderTimelineEntry>,
    pub journal_entries: Vec<WatchBotJournalEntry>,
    pub events: Vec<WatchBotEvent>,
    #[serde(default)]
    pub recent_blocks: Vec<WatchBotBlockRecord>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub job_last_error: Option<String>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub job_buy_halt: Option<WatchBotBuyHalt>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub job_last_cycle_metrics: Option<super::cycle_metrics::CycleMetrics>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub protective_stop_price: Option<f64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub protective_take_profit_price: Option<f64>,
}

/// One merged blocked/rejected order-attempt entry (job-owned, bounded).
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
pub struct WatchBotBlockRecord {
    pub timestamp: String,
    pub first_seen_at: String,
    pub count: u32,
    pub signal_label: String,
    pub status: String,
    pub message: String,
}

#[derive(Debug, Clone, Default)]
pub(super) struct WatchBotState {
    pub(super) workspaces: HashMap<super::workspace::WorkspaceKey, WatchBotWorkspaceFile>,
    /// Exact workspace files that existed but could not be read or parsed.
    /// These keys remain fail-closed until a clean restart can load them.
    pub(super) unavailable_workspaces: HashMap<super::workspace::WorkspaceKey, String>,
    /// A directory/iterator failure can prevent key enumeration entirely. In
    /// that case every write for the affected workspace kind is blocked.
    pub(super) unavailable_workspace_kinds: HashMap<String, String>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct WatchBotBuyHalt {
    pub reason: String,
    pub since: String,
}

#[derive(Debug, Clone, Serialize, Deserialize, PartialEq, Eq)]
#[serde(rename_all = "snake_case")]
pub enum WatchBotBuySlotState { Reserved, Confirmed, Released }

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct WatchBotBuySlot {
    pub date: String,
    pub state: WatchBotBuySlotState,
}

#[derive(Debug, Clone, Default, Serialize, Deserialize)]
pub struct WatchBotDailyBuys {
    pub date: String,
    pub confirmed_ids: std::collections::BTreeSet<String>,
    /// ID -> submission trading date; unresolved prior-day slots survive rollover.
    pub reserved_ids: BTreeMap<String, String>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct ProtectRebaseRecord {
    pub from_cursor_ts: Option<i64>,
    pub to_cursor_ts: i64,
    pub reason: String,
    pub operator: String,
    pub at: String,
}
#[derive(Debug, Clone, Deserialize)]
pub struct ProtectRebaseRequest {
    #[serde(default)]
    pub user_id: String,
    #[serde(default)]
    pub mode: String,
    #[serde(default)]
    pub workspace_kind: String,
    pub reason: String,
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    fn min_request() -> serde_json::Value {
        json!({"name":"n","strategy_name":"s","strategy_id":"s","stocks":[{"code":"005930","exchange":"KRX"}],
               "risk_policy":{"max_symbol_exposure_pct":10.0,"volatility_lookback_bars":20},
               "execution_policy":{"slicing_mode":"none"}, "block_buy_on_vi": true,
               "user_id":"u","mode":"prod","workspace_kind":"dry-run"})
    }

    #[test]
    fn upsert_request_rejects_unknown_keys_top_level_and_nested() {
        UpsertWatchBotJobRequest::from_strict_json(min_request()).unwrap();
        for typo in ["max_open_posisions", "daily_loss_limit", "foo_typo"] {
            let mut v = min_request(); v[typo] = json!(1);
            let err = UpsertWatchBotJobRequest::from_strict_json(v).unwrap_err();
            assert!(err.contains(typo), "{err}");
        }
        let mut v = min_request(); v["risk_policy"]["max_symbol_exposure"] = json!(1);
        assert!(UpsertWatchBotJobRequest::from_strict_json(v).unwrap_err().contains("risk_policy.max_symbol_exposure"));
        let mut v = min_request(); v["risk_policy"]["typo_null"] = json!(null);
        assert!(UpsertWatchBotJobRequest::from_strict_json(v).unwrap_err().contains("risk_policy.typo_null"));
        let mut v = min_request(); v["risk_policy"]["max_symbol_exposure_pct"] = json!(null);
        UpsertWatchBotJobRequest::from_strict_json(v).unwrap();
        let mut v = min_request(); v["execution_policy"]["slicng_mode"] = json!("x");
        assert!(UpsertWatchBotJobRequest::from_strict_json(v).unwrap_err().contains("execution_policy.slicng_mode"));
        let mut v = min_request(); v["stocks"][0]["exhange"] = json!("KRX");
        assert!(UpsertWatchBotJobRequest::from_strict_json(v).unwrap_err().contains("stocks[0].exhange"));
    }

    #[test]
    fn persisted_job_config_still_loads_with_legacy_unknown_keys() {
        let mut v = serde_json::to_value(
            serde_json::from_value::<WatchBotJobConfig>(min_job_config_json()).unwrap(),
        ).unwrap();
        v["legacy_removed_field"] = json!(7);
        v["risk_policy"]["legacy_removed_risk"] = json!(1);
        v["execution_policy"]["legacy_removed_exec"] = json!(1);
        v["stocks"][0]["legacy_removed_stock"] = json!(1);
        serde_json::from_value::<WatchBotJobConfig>(v).unwrap();
    }

    /// `job-payload.ts` 가 보내는 모든 키(최상위·risk_policy·execution_policy·stocks) + Go 프록시 주입 키.
    #[test]
    fn frontend_job_payload_with_every_key_passes_strict_parse() {
        let payload: Value = serde_json::from_str(r#"{
            "user_id":"u","mode":"prod","workspace_kind":"live-order",
            "name":"n","strategy_id":"s","strategy_name":"s","strategy_kind":"yaml","params":{"a":1},
            "builder_state":{"x":1},
            "stocks":[{"code":"005930","name":"삼성전자","exchange":"kospi","exchange_name":"코스피",
                       "position_limit_amount":1000000,"position_limit_ratio_pct":10.0}],
            "interval_seconds":60,"quantity_per_trade":1,"buy_sizing_basis":"fixed_quantity","buy_sizing_value":1.0,
            "risk_stop_loss_pct":2.0,"sell_sizing_basis":"all","sell_sizing_value":100.0,"signal_timeframe":"1d",
            "position_limit_basis":"amount","position_limit_amount":1000000,"position_limit_ratio_pct":10.0,
            "daily_loss_limit_pct":3.0,"max_drawdown_limit_pct":10.0,"consecutive_loss_limit":3,"max_concurrent_positions":5,
            "risk_policy":{
                "volatility_target_annual_pct":15.0,"volatility_lookback_bars":20,"volatility_max_scale":2.0,
                "max_account_gross_exposure_pct":100.0,"max_account_net_exposure_pct":100.0,"max_symbol_exposure_pct":20.0,
                "max_sector_exposure_pct":40.0,"max_factor_exposure_pct":40.0,"max_pair_correlation":0.8,
                "correlation_lookback_bars":60,"classifications":{"005930":{"sector":"it","factors":["value"]}},
                "rejection_rate_limit_pct":50.0,"rejection_window_orders":10,"rejection_min_samples":5,
                "long_term_thesis":"t","long_term_target_price":100.0,"long_term_horizon_date":"2027-01-01",
                "long_term_fundamental_metric":"per","long_term_fundamental_baseline":10.0,
                "long_term_max_deterioration_pct":20.0,"expected_dividend_yield_pct":2.0,"dividend_tax_rate_pct":15.4},
            "protective_stop_price":1.0,"protective_take_profit_price":2.0,"use_broker_stop":false,
            "rebalance_cadence":"weekly","order_price_type":"limit","limit_slippage_cap_pct":0.5,"approval_mode":"auto",
            "execution_policy":{
                "limit_timeout_seconds":30,"max_cancel_replace":2,"partial_fill_policy":"cancel","slicing_mode":"twap",
                "slice_count":3,"slice_interval_seconds":10,"max_book_participation_pct":10.0,"venue_routing":"auto",
                "fixed_venue":"KRX","fallback_venue":"NXT","krx_fee_bps":1.5,"nxt_fee_bps":1.2},
            "paper_starting_cash":10000000,"commission_rate_pct":0.015,"tax_rate_pct":0.18,"slippage_rate_pct":0.0,
            "dry_run":false,"auto_sell":true,"block_buy_on_vi":true,"enabled":false,"cooldown_seconds":60,
            "entry_allowed_after_hhmm":"0900","entry_allowed_before_hhmm":"1500","force_exit_at_hhmm":"1520",
            "allow_overnight":false,"market_session":"J","us_daily_signal_timing":"after_settlement","live_confirmed":false
        }"#).unwrap();
        UpsertWatchBotJobRequest::from_strict_json(payload).unwrap();
    }

    fn min_job_config_json() -> serde_json::Value {
        json!({"id":"j","name":"n","strategy_name":"s","stocks":[{"code":"005930","exchange":"KRX"}]})
    }

    #[test]
    fn persisted_vi_option_migrates_legacy_key_and_round_trips_canonical_fields() {
        for (options, enabled, migrated) in [
            (json!({}), false, false),
            (json!({"block_buy_on_market_halt":false}), false, false),
            (json!({"block_buy_on_market_halt":true}), true, true),
            // Both keys present: the canonical key wins and the legacy key is
            // ignored, so a stale legacy value cannot undo a canonical save.
            (json!({"block_buy_on_vi":false,"block_buy_on_market_halt":true}), false, false),
            (json!({"block_buy_on_vi":true,"block_buy_on_market_halt":false}), true, false),
            (json!({"block_buy_on_vi":true,"block_buy_on_market_halt":true}), true, false),
        ] {
            let mut input = json!({"id":"legacy","name":"Legacy","strategy_name":"fixture"});
            input.as_object_mut().unwrap().extend(options.as_object().unwrap().clone());
            let job: WatchBotPersistedJob = serde_json::from_value(json!({"config":input})).unwrap();
            assert_eq!(job.config.vi_guard.block_buy_on_vi, enabled);
            let saved = serde_json::to_value(job).unwrap();
            assert_eq!(saved["config"]["block_buy_on_vi"], enabled);
            assert!(saved["config"].get("block_buy_on_market_halt").is_none());
            assert_eq!(saved["config"]["vi_block_migrated_from_market_halt"], migrated);
            let reloaded: WatchBotPersistedJob = serde_json::from_value(saved).unwrap();
            assert_eq!(reloaded.config.vi_guard.vi_block_migrated_from_market_halt, migrated);
        }
    }
}
