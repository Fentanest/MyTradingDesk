//! Durable per-job ownership checkpoint.
//!
//! `fills` is a bounded display/audit surface. It must never be the only source
//! of truth for an open position or an active order. Terminal fills are folded
//! once into an accounting checkpoint; active intents are retained and replayed
//! on top until they become terminal.

use std::collections::{BTreeMap, BTreeSet, HashMap};

use chrono::DateTime;

use super::lifecycle::now_rfc3339;
use super::reconcile::apply_reconciled_fill_to_row;
use super::{
    apply_cash_delta, refresh_strategy_row_metrics, WatchBotFill, WatchBotMoney,
    WatchBotOwnedPosition, WatchBotOwnershipAdjustment, WatchBotOwnershipIssue,
    WatchBotPerformanceSummary, WatchBotPersistedJob, WatchBotStock, WatchBotStockRuntime,
    WatchBotWorkspaceFile, MAX_FILLS_PER_JOB,
};

pub(super) const OWNERSHIP_SCHEMA_VERSION: u32 = 2;
pub(super) const OWNERSHIP_READY: &str = "ready";
pub(super) const OWNERSHIP_ADMISSION_REQUIRED: &str = "admission_required";
pub(super) const PROVENANCE_FILL: &str = "fill";
pub(super) const PROVENANCE_OPERATOR_CONFIRMED: &str = "operator_confirmed";
pub(super) const PROVENANCE_CONFIG_INFERRED: &str = "config_inferred";
pub(super) const PROVENANCE_UNKNOWN: &str = "unknown";
pub(super) const OWNERSHIP_CONFIRMATION_WINDOW_SECONDS: i64 = 60;

#[derive(Debug, Default)]
pub(super) struct OwnershipObservationChanges {
    pub(super) semantic_job_ids: BTreeSet<String>,
    pub(super) telemetry_changed: bool,
}

#[derive(Debug, Clone, PartialEq, Eq, PartialOrd, Ord)]
pub(super) struct OwnershipScopeKey {
    pub(super) provider: String,
    pub(super) profile: String,
    pub(super) account: String,
    pub(super) currency: String,
}

#[derive(Debug, Clone)]
pub(super) struct OwnershipObservationTarget {
    pub(super) scope: OwnershipScopeKey,
    pub(super) stocks: Vec<WatchBotStock>,
}

#[derive(Debug, Clone)]
pub(super) enum OwnershipObservationResult {
    Success(BTreeMap<String, u64>),
    FetchFailed,
    ScopeUnavailable(String),
}

#[derive(Debug, Clone)]
pub(super) struct OwnershipBrokerObservation {
    pub(super) scope: OwnershipScopeKey,
    pub(super) observation_id: String,
    pub(super) observed_at: String,
    pub(super) kind: String,
    pub(super) result: OwnershipObservationResult,
}

#[derive(Debug, Clone)]
pub(super) struct OwnershipExecutionScope {
    pub(super) job_id: String,
    pub(super) provider: String,
    pub(super) profile: String,
    pub(super) account: String,
    pub(super) currency: String,
}

fn normalized_code(value: &str) -> String {
    value.trim().to_ascii_uppercase()
}

fn normalized_provider(value: &str) -> String {
    value.trim().to_ascii_lowercase()
}

fn normalized_profile(value: &str) -> String {
    value.trim().to_ascii_lowercase()
}

fn provider_requires_account(provider: &str) -> bool {
    matches!(
        normalized_provider(provider).as_str(),
        "kis" | "ls" | "kiwoom"
    )
}

pub(super) fn ownership_scope_complete(
    provider: &str,
    profile: &str,
    account: &str,
    currency: &str,
) -> bool {
    let provider = normalized_provider(provider);
    !provider.is_empty()
        && !normalized_profile(profile).is_empty()
        && !currency.trim().is_empty()
        && (!provider_requires_account(&provider)
            || !super::normalize_account_scope(account).is_empty())
}

pub(super) fn provenance_is_authoritative(source: &str) -> bool {
    let source = source.trim().to_ascii_lowercase();
    if source == PROVENANCE_CONFIG_INFERRED {
        return false;
    }
    matches!(
        source.as_str(),
        PROVENANCE_FILL | PROVENANCE_OPERATOR_CONFIRMED
    )
}

fn scope_matches(
    provider: &str,
    profile: &str,
    account: &str,
    other_provider: &str,
    other_profile: &str,
    other_account: &str,
) -> bool {
    if normalized_provider(provider) != normalized_provider(other_provider)
        || normalized_profile(profile) != normalized_profile(other_profile)
    {
        return false;
    }
    if provider_requires_account(provider) {
        super::normalize_account_scope(account) == super::normalize_account_scope(other_account)
    } else {
        true
    }
}

fn position_owned_quantity(position: &WatchBotOwnedPosition) -> u64 {
    position.accounting.strategy_qty.unwrap_or_default()
}

pub(super) fn job_has_active_owned_intents(job: &WatchBotPersistedJob) -> bool {
    job.fills.iter().any(|fill| fill_is_active_owned_intent(fill)
        || fill.broker_stop_intent.as_ref().is_some_and(|child| child.unresolved()))
}

pub(super) fn job_has_durable_ownership(job: &WatchBotPersistedJob) -> bool {
    !job.config.dry_run
        && (job
            .ownership
            .positions
            .values()
            .any(|position| position_owned_quantity(position) > 0)
            || job
                .stocks
                .iter()
                .any(|row| row.strategy_qty.unwrap_or_default() > 0)
            || job_has_active_owned_intents(job)
            || !job.ownership.ambiguous_symbols.is_empty()
            || job.ownership.status == OWNERSHIP_ADMISSION_REQUIRED)
}

pub(super) fn validate_execution_scope_change(
    job: &WatchBotPersistedJob,
    provider: &str,
    profile: &str,
    account: &str,
    currency: &str,
) -> Result<(), String> {
    if job.config.dry_run
        || (normalized_provider(&job.config.execution_provider) == normalized_provider(provider)
            && normalized_profile(&job.config.execution_profile) == normalized_profile(profile))
    {
        return Ok(());
    }
    if job_has_active_owned_intents(job) || !job.ownership.ambiguous_symbols.is_empty() {
        return Err(
            "미결 주문 또는 미확정 소유권이 있어 실행 계좌를 변경할 수 없습니다.".to_string(),
        );
    }
    let positions = job
        .ownership
        .positions
        .values()
        .filter(|position| position_owned_quantity(position) > 0)
        .collect::<Vec<_>>();
    if positions.is_empty() {
        if job
            .stocks
            .iter()
            .any(|row| row.strategy_qty.unwrap_or_default() > 0)
        {
            return Err(
                "기존 보유 수량 · 실행 계좌 자동 변경 불가 · 소유권 확인 필요"
                    .to_string(),
            );
        }
        return Ok(());
    }
    if positions.iter().all(|position| {
        provenance_is_authoritative(&position.provenance_source)
            && ownership_scope_complete(
                &position.provider,
                &position.profile,
                &position.account,
                currency,
            )
            && scope_matches(
                &position.provider,
                &position.profile,
                &position.account,
                provider,
                profile,
                account,
            )
    }) {
        return Ok(());
    }
    Err("보유 포지션 계좌와 다른 계좌로 변경 불가".to_string())
}

pub(super) fn validate_job_deletion(job: &WatchBotPersistedJob) -> Result<(), String> {
    if !job_has_durable_ownership(job)
        && !job.ownership.positions.values().any(|position| {
            position_owned_quantity(position) > 0
                && (position.diagnostic.scope_status != "authoritative"
                    || position.diagnostic.mismatch_status != "clear")
        })
    {
        return Ok(());
    }
    Err("보유 포지션 있음 · 실전 작업 삭제 불가 · 체결·소유권 확인 필요".to_string())
}

pub(super) fn validate_stock_removal(
    job: &WatchBotPersistedJob,
    next_stocks: &[WatchBotStock],
) -> Result<(), String> {
    if job.config.dry_run {
        return Ok(());
    }
    let next_codes = next_stocks
        .iter()
        .map(|stock| normalized_code(&stock.code))
        .collect::<BTreeSet<_>>();
    let removed = protected_stock_codes(job)
        .into_iter()
        .filter(|code| !next_codes.contains(code))
        .collect::<Vec<_>>();
    if removed.is_empty() {
        return Ok(());
    }
    Err(format!(
        "보유·미결 종목 감시 목록 제거 불가: {}",
        removed.join(", ")
    ))
}

fn fill_key(fill: &WatchBotFill) -> String {
    if !fill.id.trim().is_empty() {
        return fill.id.trim().to_string();
    }
    if let Some(intent) = fill
        .client_intent_id
        .as_deref()
        .map(str::trim)
        .filter(|value| !value.is_empty())
    {
        return format!("intent:{intent}");
    }
    format!(
        "legacy:{}:{}:{}:{}",
        fill.timestamp,
        normalized_code(&fill.stock_code),
        fill.side.trim().to_ascii_uppercase(),
        fill.order_id.as_deref().unwrap_or_default().trim()
    )
}

pub(super) fn fill_is_terminal(fill: &WatchBotFill) -> bool {
    if fill.dry_run {
        return true;
    }
    let status = fill
        .reconciliation_status
        .as_deref()
        .unwrap_or_default()
        .trim()
        .to_ascii_lowercase();
    if matches!(
        status.as_str(),
        "filled" | "cancelled" | "canceled" | "rejected" | "expired" | "partial_cancelled"
    ) {
        return true;
    }
    if matches!(
        status.as_str(),
        "intent_persisted" | "submitted" | "partial" | "submission_unknown" | "unknown"
            | "cancel_pending" | "cancel_unknown"
    ) {
        return false;
    }
    if fill.remaining_quantity == Some(0) {
        return true;
    }
    // Pre-intent live ledgers represented one completed execution per row.
    fill.client_intent_id.is_none() && fill.order_id.is_none() && fill.quantity > 0
}

pub(super) fn fill_is_active_owned_intent(fill: &WatchBotFill) -> bool {
    !fill.dry_run
        && !fill_is_terminal(fill)
        && (fill.client_intent_id.is_some() || fill.order_id.is_some())
}

fn empty_performance(
    previous: &WatchBotPerformanceSummary,
    fallback_initial_capital: u64,
) -> WatchBotPerformanceSummary {
    let initial_capital = previous
        .initial_capital
        .max(fallback_initial_capital)
        .max(1);
    WatchBotPerformanceSummary {
        initial_capital,
        current_equity: initial_capital,
        cash_balance: initial_capital,
        total_return_pct: Some(0.0),
        max_drawdown_pct: previous.max_drawdown_pct,
        day_start_equity: previous.day_start_equity,
        day_start_date: previous.day_start_date.clone(),
        peak_equity: previous.peak_equity,
        consecutive_losses: previous.consecutive_losses,
        updated_at: previous.updated_at.clone(),
        ..WatchBotPerformanceSummary::default()
    }
}

fn stock_descriptor(job: &WatchBotPersistedJob, row: &WatchBotStockRuntime) -> WatchBotStock {
    job.config
        .stocks
        .iter()
        .find(|stock| stock.code.eq_ignore_ascii_case(&row.code))
        .cloned()
        .unwrap_or_else(|| WatchBotStock {
            code: row.code.clone(),
            name: row.name.clone(),
            exchange: row.exchange.clone(),
            exchange_name: row.exchange_name.clone(),
            position_limit_amount: None,
            position_limit_ratio_pct: None,
        })
}

fn empty_accounting_row(job: &WatchBotPersistedJob, code: &str) -> WatchBotStockRuntime {
    let runtime = job
        .stocks
        .iter()
        .find(|row| row.code.eq_ignore_ascii_case(code));
    let configured = job
        .config
        .stocks
        .iter()
        .find(|stock| stock.code.eq_ignore_ascii_case(code));
    WatchBotStockRuntime {
        code: code.to_string(),
        name: runtime
            .map(|row| row.name.clone())
            .filter(|value| !value.trim().is_empty())
            .or_else(|| configured.map(|stock| stock.name.clone()))
            .unwrap_or_default(),
        exchange: runtime
            .map(|row| row.exchange.clone())
            .filter(|value| !value.trim().is_empty())
            .or_else(|| configured.map(|stock| stock.exchange.clone()))
            .unwrap_or_default(),
        exchange_name: runtime
            .map(|row| row.exchange_name.clone())
            .filter(|value| !value.trim().is_empty())
            .or_else(|| configured.map(|stock| stock.exchange_name.clone()))
            .unwrap_or_default(),
        strategy_qty: Some(0),
        strategy_cost_amount: Some(0),
        strategy_market_value: Some(0),
        strategy_realized_pnl: Some(0),
        strategy_unrealized_pnl: Some(0),
        ..WatchBotStockRuntime::default()
    }
}

fn current_generation(data_root: &str, code: &str, at: &str) -> Option<u32> {
    let path = std::path::Path::new(data_root).join("symbol-lifecycle.json");
    let raw = std::fs::read_to_string(path).ok()?;
    let ledger = serde_json::from_str::<crate::master::DomesticLifecycleLedger>(&raw).ok()?;
    crate::master::lifecycle_generation_at(&ledger, code, at).map(|row| row.generation)
}

fn fill_timestamp(fill: &WatchBotFill) -> i64 {
    DateTime::parse_from_rfc3339(&fill.timestamp)
        .map(|value| value.timestamp_micros())
        .unwrap_or_default()
}

fn update_position_provenance(position: &mut WatchBotOwnedPosition, fill: &WatchBotFill) {
    if !fill.provider.trim().is_empty() {
        position.provider = fill.provider.clone();
    }
    if !fill.profile.trim().is_empty() {
        position.profile = fill.profile.clone();
    }
    if !fill.account.trim().is_empty() {
        position.account = fill.account.clone();
    }
    if ownership_scope_complete(
        &fill.provider,
        &fill.profile,
        &fill.account,
        // Currency is a job-level ledger invariant, not a fill field. This
        // marker only asks whether the provider-specific identity is complete.
        "JOB_CURRENCY",
    ) {
        position.provenance_source = PROVENANCE_FILL.to_string();
    }
    if fill
        .venue
        .as_deref()
        .is_some_and(|value| !value.trim().is_empty())
    {
        position.original_venue = fill.venue.clone();
    }
}

fn recompute_base_performance(job: &mut WatchBotPersistedJob) {
    let performance = &mut job.ownership.performance;
    performance.position_value = 0;
    performance.realized_pnl = job
        .ownership
        .positions
        .values()
        .map(|position| {
            position
                .accounting
                .strategy_realized_pnl
                .unwrap_or_default()
        })
        .sum();
    performance.unrealized_pnl = 0;
    performance.total_pnl = performance.realized_pnl;
    performance.closed_trades = job
        .ownership
        .positions
        .values()
        .map(|position| position.accounting.strategy_closed_trades)
        .sum();
    performance.winning_trades = job
        .ownership
        .positions
        .values()
        .map(|position| position.accounting.strategy_winning_trades)
        .sum();
    performance.losing_trades = job
        .ownership
        .positions
        .values()
        .map(|position| position.accounting.strategy_losing_trades)
        .sum();
    performance.win_rate_pct = (performance.closed_trades > 0)
        .then(|| (performance.winning_trades as f64 / performance.closed_trades as f64) * 100.0);
    performance.current_equity = performance.cash_balance;
    performance.total_return_pct = Some(
        ((performance.current_equity as f64 - performance.initial_capital.max(1) as f64)
            / performance.initial_capital.max(1) as f64)
            * 100.0,
    );
    performance.updated_at = Some(now_rfc3339());
}

/// WTS #33: the conservative cost reserve a fill currently needs, derived from
/// the fill's own facts (settled fees/taxes and a resolved fund-tax estimate
/// need none). Mirrors `apply_reconciled_fill_to_row`'s bound for a terminal
/// fill that closes the quantity it sells.
fn recomputed_cost_reserve(fill: &WatchBotFill, money: WatchBotMoney) -> u64 {
    let is_sell = fill.side.eq_ignore_ascii_case("SELL");
    let gross = fill
        .gross_amount
        .unwrap_or_else(|| fill.price.saturating_mul(fill.quantity));
    let gain = fill.realized_pnl.unwrap_or_default();
    let fund_tax_unknown =
        is_sell && fill.fund_tax.as_ref().is_some_and(|record| record.estimate.is_none());
    super::cost_schedule::unconfirmed_cost_bound(
        money.is_us(),
        money.scale,
        gross,
        gain,
        fill.fee_amount.is_none(),
        is_sell && fill.tax_amount.is_none(),
        fund_tax_unknown,
    )
}

/// WTS #33: when a late settlement or fund-tax basis lowers a folded fill's
/// needed reserve, release only the difference from the position's reserve.
/// Quantity and realized PnL stay untouched (they were folded once).
fn release_resolved_fill_reserves(
    job: &mut WatchBotPersistedJob,
    folded: &BTreeSet<String>,
    money: WatchBotMoney,
) {
    for fill in job.fills.iter_mut() {
        if fill.dry_run || !folded.contains(&fill_key(fill)) {
            continue;
        }
        let Some(reserved) = fill.folded_cost_reserve else {
            continue;
        };
        let recomputed = recomputed_cost_reserve(fill, money);
        if recomputed >= reserved {
            continue;
        }
        let reduction = reserved - recomputed;
        let code = normalized_code(&fill.stock_code);
        if let Some(position) = job.ownership.positions.get_mut(&code) {
            let current = position.accounting.strategy_cost_reserve.unwrap_or_default();
            let next = current.saturating_sub(reduction);
            position.accounting.strategy_cost_reserve = (next > 0).then_some(next);
            // No new fill re-projects the runtime row this cycle, so keep its
            // reserve in step with the authoritative accounting value.
            position.runtime.strategy_cost_reserve = position.accounting.strategy_cost_reserve;
        }
        fill.folded_cost_reserve = Some(recomputed);
    }
}

fn fold_terminal_fills(job: &mut WatchBotPersistedJob, money: WatchBotMoney) {
    if job.ownership.status != OWNERSHIP_READY {
        return;
    }
    let mut folded = job
        .ownership
        .compacted_fill_ids
        .iter()
        .cloned()
        .collect::<BTreeSet<_>>();
    // WTS #33: a late settlement may resolve costs an already folded fill
    // reserved. Release that difference before adding new folds.
    release_resolved_fill_reserves(job, &folded, money);
    let mut candidates = job
        .fills
        .iter()
        .enumerate()
        .filter(|(_, fill)| {
            !fill.dry_run && fill_is_terminal(fill) && !folded.contains(&fill_key(fill))
        })
        .map(|(index, fill)| (index, fill.clone()))
        .collect::<Vec<_>>();
    candidates.sort_by_key(|(_, fill)| fill_timestamp(fill));
    for (fill_index, mut fill) in candidates {
        let key = fill_key(&fill);
        if !folded.insert(key.clone()) {
            continue;
        }
        let code = normalized_code(&fill.stock_code);
        if code.is_empty() {
            job.ownership.compacted_fill_ids.push(key);
            continue;
        }
        let accounting = job
            .ownership
            .positions
            .get(&code)
            .map(|position| position.accounting.clone())
            .unwrap_or_else(|| empty_accounting_row(job, &code));
        let runtime = job
            .ownership
            .positions
            .get(&code)
            .map(|position| position.runtime.clone())
            .unwrap_or_else(|| accounting.clone());
        let descriptor = stock_descriptor(job, &runtime);
        let position =
            job.ownership
                .positions
                .entry(code)
                .or_insert_with(|| WatchBotOwnedPosition {
                    stock: descriptor,
                    accounting,
                    runtime,
                    ..WatchBotOwnedPosition::default()
                });
        // Apply the fill on top of the latest non-accounting runtime state while
        // keeping the checkpoint's accounting fields authoritative. This keeps
        // graph state changes made between fills and the fill's own state update.
        let mut next = position.runtime.clone();
        overwrite_accounting_fields(&mut next, &position.accounting);
        let reserve_before = next.strategy_cost_reserve.unwrap_or_default();
        let cash_delta = apply_reconciled_fill_to_row(&mut next, &mut fill, money);
        let reserve_added = next
            .strategy_cost_reserve
            .unwrap_or_default()
            .saturating_sub(reserve_before);
        position.accounting = next.clone();
        position.runtime = next;
        update_position_provenance(position, &fill);
        // A fill owns provenance and accounting facts, but it does not know the
        // currently resolved broker account. Scope diagnostics are completed by
        // the semantic reducer at the same durable evaluation boundary.
        position.updated_at = Some(now_rfc3339());
        // The bounded display row is also the research/timeline evidence. Do
        // not leave its close quantity and realized result behind on a clone.
        job.fills[fill_index].position_qty_after = fill.position_qty_after;
        job.fills[fill_index].realized_pnl = fill.realized_pnl;
        job.fills[fill_index].fund_tax = fill.fund_tax.clone();
        job.fills[fill_index].note = fill.note.clone();
        // WTS #33: the exact reserve this fill added, so a later settlement can
        // release only this fill's part of the account-wide reserve.
        job.fills[fill_index].folded_cost_reserve = (reserve_added > 0).then_some(reserve_added);
        job.ownership.performance.cash_balance =
            apply_cash_delta(job.ownership.performance.cash_balance, cash_delta);
        job.ownership.compacted_fill_ids.push(key);
    }
    recompute_base_performance(job);
    job.ownership.updated_at = Some(now_rfc3339());
}

pub(super) fn reconcile_job_ownership(job: &mut WatchBotPersistedJob, money: WatchBotMoney) {
    fold_terminal_fills(job, money);
}

pub(super) fn ensure_job_ownership(
    job: &mut WatchBotPersistedJob,
    data_root: &str,
    money: WatchBotMoney,
) -> bool {
    if job.config.dry_run || job.ownership.schema_version == OWNERSHIP_SCHEMA_VERSION {
        return false;
    }
    if job.ownership.schema_version == 1 {
        job.ownership.schema_version = OWNERSHIP_SCHEMA_VERSION;
        for position in job.ownership.positions.values_mut() {
            // Version 1 has no durable proof whether these fields came from a
            // fill or the legacy admission's current-config fallback.
            position.provenance_source = PROVENANCE_UNKNOWN.to_string();
            let quantity = position_owned_quantity(position);
            let now = now_rfc3339();
            apply_position_scope_axis(
                position,
                quantity,
                Some((
                    "ownership_scope_unknown",
                    "scope_unknown",
                    "소유 계좌 미확인 · 자동 주문 차단"
                        .to_string(),
                )),
                &now,
            );
            position.diagnostic.updated_at = Some(now);
        }
        job.ownership.updated_at = Some(now_rfc3339());
        return true;
    }
    job.ownership.schema_version = OWNERSHIP_SCHEMA_VERSION;
    job.ownership.performance = empty_performance(&job.performance, job.config.paper_starting_cash);
    let has_unexplained_runtime_position = job.fills.is_empty()
        && job
            .stocks
            .iter()
            .any(|row| row.strategy_qty.unwrap_or_default() > 0);
    if job.fills.len() >= MAX_FILLS_PER_JOB || has_unexplained_runtime_position {
        let mut ambiguous = job
            .stocks
            .iter()
            .filter(|row| row.strategy_qty.unwrap_or_default() > 0)
            .map(|row| normalized_code(&row.code))
            .chain(
                job.fills
                    .iter()
                    .filter(|fill| fill_is_active_owned_intent(fill))
                    .map(|fill| normalized_code(&fill.stock_code)),
            )
            .filter(|code| !code.is_empty())
            .collect::<Vec<_>>();
        ambiguous.sort();
        ambiguous.dedup();
        // The persisted runtime/performance is the only surviving checkpoint
        // for a capped legacy job. It may be adopted only through the explicit
        // per-symbol decisions below; retained terminal display rows must not
        // be replayed on top of that checkpoint.
        job.ownership.performance = job.performance.clone();
        if job.ownership.performance.initial_capital == 0 {
            job.ownership.performance.initial_capital = job.config.paper_starting_cash.max(1);
        }
        job.ownership.compacted_fill_ids = job
            .fills
            .iter()
            .filter(|fill| fill_is_terminal(fill))
            .map(fill_key)
            .collect();
        job.ownership.status = if ambiguous.is_empty() {
            OWNERSHIP_READY.to_string()
        } else {
            OWNERSHIP_ADMISSION_REQUIRED.to_string()
        };
        job.ownership.ambiguous_symbols = ambiguous;
        job.ownership.updated_at = Some(now_rfc3339());
        if job.ownership.status == OWNERSHIP_READY {
            sync_job_runtime(job, data_root);
        }
        return true;
    }
    job.ownership.status = OWNERSHIP_READY.to_string();
    // Seed non-accounting runtime/graph state from the legacy row first. The
    // terminal replay below is newer evidence and must win over that seed.
    sync_job_runtime(job, data_root);
    fold_terminal_fills(job, money);
    true
}

fn overwrite_accounting_fields(row: &mut WatchBotStockRuntime, accounting: &WatchBotStockRuntime) {
    row.strategy_qty = accounting.strategy_qty;
    row.strategy_avg_entry_price = accounting.strategy_avg_entry_price;
    row.strategy_cost_amount = accounting.strategy_cost_amount;
    row.strategy_market_value = accounting.strategy_market_value;
    row.strategy_realized_pnl = accounting.strategy_realized_pnl;
    row.strategy_cost_reserve = accounting.strategy_cost_reserve;
    row.strategy_tax_basis = accounting.strategy_tax_basis;
    row.strategy_unrealized_pnl = accounting.strategy_unrealized_pnl;
    row.strategy_closed_trades = accounting.strategy_closed_trades;
    row.strategy_winning_trades = accounting.strategy_winning_trades;
    row.strategy_losing_trades = accounting.strategy_losing_trades;
}

fn reset_accounting_fields(row: &mut WatchBotStockRuntime) {
    row.strategy_qty = Some(0);
    row.strategy_avg_entry_price = None;
    row.strategy_cost_amount = Some(0);
    row.strategy_market_value = Some(0);
    row.strategy_realized_pnl = Some(0);
    row.strategy_cost_reserve = None;
    row.strategy_tax_basis = None;
    row.strategy_unrealized_pnl = Some(0);
    row.strategy_closed_trades = 0;
    row.strategy_winning_trades = 0;
    row.strategy_losing_trades = 0;
}

pub(super) fn rebuild_job_owned_state(
    job: &mut WatchBotPersistedJob,
    rows: &mut [WatchBotStockRuntime],
    price_map: &HashMap<String, super::GatewayBatchPrice>,
    money: WatchBotMoney,
) {
    if job.ownership.status != OWNERSHIP_READY {
        for row in rows.iter_mut() {
            reset_accounting_fields(row);
        }
        job.performance = empty_performance(&job.performance, job.config.paper_starting_cash);
        return;
    }
    fold_terminal_fills(job, money);
    let mut row_indices = HashMap::<String, usize>::new();
    for (index, row) in rows.iter_mut().enumerate() {
        reset_accounting_fields(row);
        row_indices.insert(normalized_code(&row.code), index);
    }
    for (code, position) in &job.ownership.positions {
        let Some(index) = row_indices.get(code).copied() else {
            continue;
        };
        let current_code = rows[index].code.clone();
        let current_name = rows[index].name.clone();
        let current_exchange = rows[index].exchange.clone();
        let current_exchange_name = rows[index].exchange_name.clone();
        // The ownership copy never carries the decision record; keep the row's own.
        let current_explain = rows[index].last_explain.take();
        rows[index] = position.runtime.clone();
        rows[index].last_explain = current_explain;
        rows[index].code = current_code;
        if !current_name.trim().is_empty() {
            rows[index].name = current_name;
        }
        if !current_exchange.trim().is_empty() {
            rows[index].exchange = current_exchange;
        }
        if !current_exchange_name.trim().is_empty() {
            rows[index].exchange_name = current_exchange_name;
        }
        overwrite_accounting_fields(&mut rows[index], &position.accounting);
    }
    job.performance = job.ownership.performance.clone();
    let mut active = job
        .fills
        .iter_mut()
        .enumerate()
        .filter(|(_, fill)| fill_is_active_owned_intent(fill))
        .map(|(index, _)| index)
        .collect::<Vec<_>>();
    active.sort_by_key(|index| fill_timestamp(&job.fills[*index]));
    for index in active {
        let code = normalized_code(&job.fills[index].stock_code);
        let Some(row_index) = row_indices.get(&code).copied() else {
            continue;
        };
        let cash_delta =
            apply_reconciled_fill_to_row(&mut rows[row_index], &mut job.fills[index], money);
        job.performance.cash_balance = apply_cash_delta(job.performance.cash_balance, cash_delta);
    }
    job.performance.position_value = 0;
    job.performance.realized_pnl = 0;
    job.performance.unrealized_pnl = 0;
    job.performance.closed_trades = 0;
    job.performance.winning_trades = 0;
    job.performance.losing_trades = 0;
    for row in rows.iter_mut() {
        let code = normalized_code(&row.code);
        let market_price = price_map
            .get(&code)
            .map(|quote| quote.price)
            .filter(|value| value.is_finite() && *value > 0.0)
            .unwrap_or_else(|| row.last_price.unwrap_or_default());
        if market_price > 0.0 {
            refresh_strategy_row_metrics(row, market_price, money);
        }
        job.performance.position_value = job
            .performance
            .position_value
            .saturating_add(row.strategy_market_value.unwrap_or_default());
        job.performance.realized_pnl += row.strategy_realized_pnl.unwrap_or_default();
        job.performance.unrealized_pnl += row.strategy_unrealized_pnl.unwrap_or_default();
        job.performance.closed_trades = job
            .performance
            .closed_trades
            .saturating_add(row.strategy_closed_trades);
        job.performance.winning_trades = job
            .performance
            .winning_trades
            .saturating_add(row.strategy_winning_trades);
        job.performance.losing_trades = job
            .performance
            .losing_trades
            .saturating_add(row.strategy_losing_trades);
    }
    job.performance.current_equity = job
        .performance
        .cash_balance
        .saturating_add(job.performance.position_value);
    job.performance.total_pnl = job.performance.realized_pnl + job.performance.unrealized_pnl;
    job.performance.win_rate_pct = (job.performance.closed_trades > 0).then(|| {
        (job.performance.winning_trades as f64 / job.performance.closed_trades as f64) * 100.0
    });
    job.performance.total_return_pct = Some(
        ((job.performance.current_equity as f64 - job.performance.initial_capital.max(1) as f64)
            / job.performance.initial_capital.max(1) as f64)
            * 100.0,
    );
}

pub(super) fn owned_quantity_for_symbol(
    job: &WatchBotPersistedJob,
    symbol: &str,
    money: WatchBotMoney,
) -> u64 {
    if job.config.dry_run {
        return job
            .stocks
            .iter()
            .find(|row| row.code.eq_ignore_ascii_case(symbol))
            .and_then(|row| row.strategy_qty)
            .unwrap_or_default();
    }
    if job.ownership.status != OWNERSHIP_READY {
        return 0;
    }
    let code = normalized_code(symbol);
    let mut row = job
        .ownership
        .positions
        .get(&code)
        .map(|position| position.accounting.clone())
        .unwrap_or_else(|| empty_accounting_row(job, &code));
    let mut active = job
        .fills
        .iter()
        .filter(|fill| {
            fill_is_active_owned_intent(fill) && fill.stock_code.eq_ignore_ascii_case(symbol)
        })
        .cloned()
        .collect::<Vec<_>>();
    active.sort_by_key(fill_timestamp);
    for mut fill in active {
        apply_reconciled_fill_to_row(&mut row, &mut fill, money);
    }
    row.strategy_qty.unwrap_or_default()
}

pub(super) fn protected_stock_codes(job: &WatchBotPersistedJob) -> Vec<String> {
    let mut codes = BTreeSet::<String>::new();
    if job.config.dry_run {
        codes.extend(
            job.stocks
                .iter()
                .filter(|row| row.strategy_qty.unwrap_or_default() > 0)
                .map(|row| normalized_code(&row.code)),
        );
    } else {
        codes.extend(
            job.ownership
                .positions
                .iter()
                .filter_map(|(code, position)| {
                    (position.accounting.strategy_qty.unwrap_or_default() > 0).then(|| code.clone())
                }),
        );
        codes.extend(
            job.fills
                .iter()
                .filter(|fill| fill_is_active_owned_intent(fill)
                    || fill.broker_stop_intent.as_ref().is_some_and(|child| child.unresolved()))
                .map(|fill| normalized_code(&fill.stock_code)),
        );
        codes.extend(job.ownership.ambiguous_symbols.iter().cloned());
    }
    codes.into_iter().filter(|code| !code.is_empty()).collect()
}

/// Exact descriptors for the same durable protection set used by polling,
/// local prefiltering, and event subscriptions. Ownership provenance wins over
/// a current master row so a page-out, market move, or missing master cannot
/// erase the route needed to manage an already-owned position.
pub(super) fn protected_stocks(job: &WatchBotPersistedJob) -> Vec<WatchBotStock> {
    let protected = protected_stock_codes(job)
        .into_iter()
        .collect::<BTreeSet<_>>();
    protected
        .into_iter()
        .map(|code| {
            job.ownership
                .positions
                .get(&code)
                .map(|position| position.stock.clone())
                .or_else(|| {
                    job.config
                        .stocks
                        .iter()
                        .find(|stock| stock.code.eq_ignore_ascii_case(&code))
                        .cloned()
                })
                .or_else(|| {
                    job.stocks
                        .iter()
                        .find(|row| row.code.eq_ignore_ascii_case(&code))
                        .map(|row| stock_descriptor(job, row))
                })
                .unwrap_or_else(|| WatchBotStock {
                    code,
                    ..WatchBotStock::default()
                })
        })
        .collect()
}

/// Runtime consumers must keep every durable ownership route even when an
/// operator removes the symbol from an authored list or a screener pages it
/// out. The authored list is restored at the persistence boundary.
pub(super) fn effective_stocks_with_protected(job: &WatchBotPersistedJob) -> Vec<WatchBotStock> {
    let mut stocks = job.config.stocks.clone();
    for protected in protected_stocks(job) {
        if !stocks
            .iter()
            .any(|stock| stock.code.eq_ignore_ascii_case(&protected.code))
        {
            stocks.push(protected);
        }
    }
    stocks
}

pub(super) fn workspace_ownership_observation_targets(
    workspace: &WatchBotWorkspaceFile,
) -> Vec<OwnershipObservationTarget> {
    let mut grouped = BTreeMap::<OwnershipScopeKey, BTreeMap<String, WatchBotStock>>::new();
    for job in &workspace.jobs {
        if job.config.dry_run || job.ownership.status != OWNERSHIP_READY {
            continue;
        }
        let currency = if job.currency.trim().is_empty() {
            super::resolve_job_money(&job.config.stocks)
                .map(|money| money.currency.to_string())
                .unwrap_or_default()
        } else {
            job.currency.trim().to_ascii_uppercase()
        };
        for (code, position) in &job.ownership.positions {
            if position_owned_quantity(position) == 0
                || !provenance_is_authoritative(&position.provenance_source)
                || !ownership_scope_complete(
                    &position.provider,
                    &position.profile,
                    &position.account,
                    &currency,
                )
            {
                continue;
            }
            let scope = OwnershipScopeKey {
                provider: normalized_provider(&position.provider),
                profile: normalized_profile(&position.profile),
                account: super::normalize_account_scope(&position.account),
                currency: currency.clone(),
            };
            grouped
                .entry(scope)
                .or_default()
                .entry(normalized_code(code))
                .or_insert_with(|| position.stock.clone());
        }
    }
    grouped
        .into_iter()
        .map(|(scope, stocks)| OwnershipObservationTarget {
            scope,
            stocks: stocks.into_values().collect(),
        })
        .collect()
}

pub(super) fn scope_is_accessible(scope: &OwnershipScopeKey, resolved_account: &str) -> bool {
    !provider_requires_account(&scope.provider)
        || (!scope.account.is_empty()
            && scope.account == super::normalize_account_scope(resolved_account))
}

fn scope_key_matches_position(
    scope: &OwnershipScopeKey,
    currency: &str,
    position: &WatchBotOwnedPosition,
) -> bool {
    scope.currency.eq_ignore_ascii_case(currency)
        && scope_matches(
            &position.provider,
            &position.profile,
            &position.account,
            &scope.provider,
            &scope.profile,
            &scope.account,
        )
}

fn latest_rfc3339<'a>(values: impl Iterator<Item = &'a str>) -> Option<String> {
    values
        .filter_map(|value| {
            DateTime::parse_from_rfc3339(value)
                .ok()
                .map(|parsed| (parsed, value.to_string()))
        })
        .max_by_key(|(parsed, _)| *parsed)
        .map(|(_, value)| value)
}

fn elapsed_at_least(start: Option<&str>, end: &str, seconds: i64) -> bool {
    let Some(start) = start.and_then(|value| DateTime::parse_from_rfc3339(value).ok()) else {
        return true;
    };
    let Ok(end) = DateTime::parse_from_rfc3339(end) else {
        return false;
    };
    end.signed_duration_since(start).num_seconds() >= seconds
}

fn observation_is_newer(
    diagnostic: &super::WatchBotOwnershipDiagnostic,
    observation: &OwnershipBrokerObservation,
) -> bool {
    if diagnostic.observation_id.as_deref() == Some(observation.observation_id.as_str()) {
        return false;
    }
    match (
        diagnostic
            .last_observed_at
            .as_deref()
            .and_then(|value| DateTime::parse_from_rfc3339(value).ok()),
        DateTime::parse_from_rfc3339(&observation.observed_at).ok(),
    ) {
        (Some(previous), Some(current)) => current > previous,
        _ => true,
    }
}

pub(super) fn job_currency(job: &WatchBotPersistedJob) -> String {
    if job.currency.trim().is_empty() {
        super::resolve_job_money(&job.config.stocks)
            .map(|money| money.currency.to_string())
            .unwrap_or_default()
    } else {
        job.currency.trim().to_ascii_uppercase()
    }
}

/// The workspace reducer is the semantic runtime owner for the scope axis.
/// `apply_position_scope_axis` is its sole ordinary field writer. Evaluation
/// persistence invokes this reducer with the resolved account after folding a
/// terminal fill, so an incomplete tuple is never exposed outside that durable
/// boundary. Migration/operator resolution remain explicit lifecycle
/// exceptions. Disabled/stopped live jobs are included so their high-severity
/// issue cannot disappear merely because they have no evaluation cycle.
pub(super) fn apply_workspace_execution_scope_diagnostics(
    workspace: &mut WatchBotWorkspaceFile,
    scopes: &[OwnershipExecutionScope],
) -> BTreeSet<String> {
    let now = now_rfc3339();
    let scopes = scopes
        .iter()
        .map(|scope| (scope.job_id.as_str(), scope))
        .collect::<HashMap<_, _>>();
    let mut changed_jobs = BTreeSet::new();
    let mut transitions = Vec::<(usize, String, String, bool)>::new();

    for (job_index, job) in workspace.jobs.iter_mut().enumerate() {
        if job.config.dry_run || job.ownership.status != OWNERSHIP_READY {
            continue;
        }
        let Some(scope) = scopes.get(job.config.id.as_str()) else {
            continue;
        };
        for (code, position) in &mut job.ownership.positions {
            let quantity = position_owned_quantity(position);
            if quantity == 0 {
                continue;
            }
            let problem = position_scope_problem(
                position,
                &scope.currency,
                &scope.provider,
                &scope.profile,
                &scope.account,
            );
            let (next_status, next_message, recovered) = match &problem {
                Some((_, status, message)) => (status.to_string(), message.clone(), false),
                None => ("authoritative".to_string(), String::new(), true),
            };
            let previous_status = position.diagnostic.scope_status.clone();
            let initialized = position.diagnostic.scope_revision > 0
                || !position.diagnostic.scope_kind.is_empty();
            if !apply_position_scope_axis(position, quantity, problem, &now) {
                continue;
            }
            changed_jobs.insert(job.config.id.clone());
            if previous_status != next_status && (initialized || !recovered) {
                transitions.push((job_index, code.clone(), next_message, recovered));
            }
        }
    }

    for (job_index, code, message, recovered) in transitions {
        super::push_event(
            &mut workspace.jobs[job_index].events,
            super::new_event(
                if recovered {
                    "ownership_scope_recovered"
                } else {
                    "ownership_scope"
                },
                if recovered { "info" } else { "error" },
                Some(&code),
                None,
                if recovered {
                    "소유 계좌 확인 복구".to_string()
                } else {
                    message
                },
                false,
                None,
            ),
        );
    }
    changed_jobs
}

fn mismatch_semantics_equal(
    left: &super::WatchBotOwnershipDiagnostic,
    right: &super::WatchBotOwnershipDiagnostic,
) -> bool {
    left.mismatch_status == right.mismatch_status
        && left.mismatch_kind == right.mismatch_kind
        && left.mismatch_severity == right.mismatch_severity
        && left.mismatch_message == right.mismatch_message
        && left.job_owned_quantity == right.job_owned_quantity
        && left.account_owned_total == right.account_owned_total
        && left.broker_quantity == right.broker_quantity
        && left.allocation_ambiguous == right.allocation_ambiguous
        && left.first_suspected_at == right.first_suspected_at
        && left.last_terminal_fill_at == right.last_terminal_fill_at
        && left.last_order_reconciled_at == right.last_order_reconciled_at
        && left.consecutive_confirmations == right.consecutive_confirmations
}

fn apply_position_scope_axis(
    position: &mut WatchBotOwnedPosition,
    quantity: u64,
    problem: Option<(&'static str, &'static str, String)>,
    updated_at: &str,
) -> bool {
    let (status, kind, severity, message) = match problem {
        Some((kind, status, message)) => (
            status.to_string(),
            kind.to_string(),
            "high".to_string(),
            message,
        ),
        None => (
            "authoritative".to_string(),
            String::new(),
            String::new(),
            String::new(),
        ),
    };
    let changed = position.diagnostic.scope_status != status
        || position.diagnostic.scope_kind != kind
        || position.diagnostic.scope_severity != severity
        || position.diagnostic.scope_message != message
        || position.diagnostic.job_owned_quantity != quantity;
    if !changed {
        return false;
    }
    position.diagnostic.scope_status = status;
    position.diagnostic.scope_kind = kind;
    position.diagnostic.scope_severity = severity;
    position.diagnostic.scope_message = message;
    position.diagnostic.scope_revision = position.diagnostic.scope_revision.saturating_add(1);
    position.diagnostic.scope_updated_at = Some(updated_at.to_string());
    position.diagnostic.job_owned_quantity = quantity;
    true
}

/// Applies one broker snapshot to every job that shares the same exact scope in
/// a single workspace mutation. Disabled/stopped jobs remain in the aggregate.
/// Fetch failures are intentionally a no-op: success-empty is represented only
/// by `Success` with an empty holdings map.
pub(super) fn apply_workspace_ownership_observations(
    workspace: &mut WatchBotWorkspaceFile,
    observations: &[OwnershipBrokerObservation],
) -> OwnershipObservationChanges {
    let mut changes = OwnershipObservationChanges::default();
    let mut transitions = Vec::<(usize, String, String, String)>::new();
    let confirmation_window =
        OWNERSHIP_CONFIRMATION_WINDOW_SECONDS.max(super::MIN_INTERVAL_SECONDS as i64);

    for observation in observations {
        if matches!(observation.result, OwnershipObservationResult::FetchFailed) {
            continue;
        }
        let mut members = Vec::<(usize, String, u64, Option<String>, Option<String>)>::new();
        for (job_index, job) in workspace.jobs.iter().enumerate() {
            if job.config.dry_run || job.ownership.status != OWNERSHIP_READY {
                continue;
            }
            let currency = job_currency(job);
            for (code, position) in &job.ownership.positions {
                let quantity = position_owned_quantity(position);
                if quantity == 0
                    || !provenance_is_authoritative(&position.provenance_source)
                    || !scope_key_matches_position(&observation.scope, &currency, position)
                {
                    continue;
                }
                let terminal = latest_rfc3339(job.fills.iter().filter_map(|fill| {
                    (fill.stock_code.eq_ignore_ascii_case(code) && fill_is_terminal(fill))
                        .then_some(fill.timestamp.as_str())
                }));
                let reconciled = latest_rfc3339(job.fills.iter().filter_map(|fill| {
                    fill.stock_code
                        .eq_ignore_ascii_case(code)
                        .then_some(fill.reconciled_at.as_deref())
                        .flatten()
                }));
                members.push((job_index, code.clone(), quantity, terminal, reconciled));
            }
        }

        if let OwnershipObservationResult::ScopeUnavailable(reason) = &observation.result {
            // Accessibility is an execution-scope concern. The manager feeds
            // the current resolved scope to the workspace scope reducer; a
            // failed holdings observation must not share or overwrite the
            // broker-quantity axis.
            let _scope_unavailable_reason = reason;
            continue;
        }

        let OwnershipObservationResult::Success(holdings) = &observation.result else {
            continue;
        };
        let mut totals = BTreeMap::<String, (u64, usize)>::new();
        for (_, code, quantity, _, _) in &members {
            let entry = totals.entry(normalized_code(code)).or_default();
            entry.0 = entry.0.saturating_add(*quantity);
            entry.1 += 1;
        }
        for (job_index, code, quantity, terminal, reconciled) in members {
            let job_id = workspace.jobs[job_index].config.id.clone();
            let (account_total, owner_count) = totals
                .get(&normalized_code(&code))
                .copied()
                .unwrap_or_default();
            let broker_quantity = holdings
                .get(&normalized_code(&code))
                .copied()
                .unwrap_or_default();
            let shortage = account_total > broker_quantity;
            let position = workspace.jobs[job_index]
                .ownership
                .positions
                .get_mut(&code)
                .expect("collected ownership member");
            if !observation_is_newer(&position.diagnostic, observation) {
                continue;
            }
            let before = position.diagnostic.clone();
            let previous = position.diagnostic.mismatch_status.clone();
            let distinct_poll = position.diagnostic.observation_id.as_deref()
                != Some(observation.observation_id.as_str());
            let confirmation_poll = observation.kind == "polling";
            let terminal_stable = elapsed_at_least(
                terminal.as_deref(),
                &observation.observed_at,
                confirmation_window,
            ) && elapsed_at_least(
                reconciled.as_deref(),
                &observation.observed_at,
                confirmation_window,
            );
            let next = if shortage {
                if previous == "clear" || (previous == "confirmed" && !terminal_stable) {
                    if confirmation_poll {
                        position.diagnostic.first_suspected_at =
                            Some(observation.observed_at.clone());
                        position.diagnostic.consecutive_confirmations = 1;
                    } else {
                        position.diagnostic.first_suspected_at = None;
                        position.diagnostic.consecutive_confirmations = 0;
                    }
                    "suspected"
                } else {
                    if confirmation_poll && position.diagnostic.first_suspected_at.is_none() {
                        position.diagnostic.first_suspected_at =
                            Some(observation.observed_at.clone());
                        position.diagnostic.consecutive_confirmations = 1;
                    } else if confirmation_poll && distinct_poll && previous != "confirmed" {
                        position.diagnostic.consecutive_confirmations = position
                            .diagnostic
                            .consecutive_confirmations
                            .saturating_add(1);
                    }
                    let enough_observations = position.diagnostic.consecutive_confirmations >= 2;
                    let enough_window = elapsed_at_least(
                        position.diagnostic.first_suspected_at.as_deref(),
                        &observation.observed_at,
                        confirmation_window,
                    );
                    if previous == "confirmed"
                        || (enough_observations && enough_window && terminal_stable)
                    {
                        "confirmed"
                    } else {
                        "suspected"
                    }
                }
            } else {
                position.diagnostic.first_suspected_at = None;
                position.diagnostic.consecutive_confirmations = 0;
                "clear"
            };
            position.diagnostic.mismatch_status = next.to_string();
            position.diagnostic.job_owned_quantity = quantity;
            position.diagnostic.account_owned_total = Some(account_total);
            position.diagnostic.broker_quantity = Some(broker_quantity);
            position.diagnostic.allocation_ambiguous = shortage && owner_count > 1;
            position.diagnostic.observation_id = Some(observation.observation_id.clone());
            position.diagnostic.observation_kind = Some(observation.kind.clone());
            position.diagnostic.last_observed_at = Some(observation.observed_at.clone());
            position.diagnostic.last_success_observed_at = Some(observation.observed_at.clone());
            position.diagnostic.last_terminal_fill_at = terminal;
            position.diagnostic.last_order_reconciled_at = reconciled;
            if shortage {
                position.diagnostic.mismatch_kind = "ownership_quantity_mismatch".to_string();
                position.diagnostic.mismatch_severity = if next == "confirmed" || owner_count > 1 {
                    "high".to_string()
                } else {
                    "warning".to_string()
                };
                position.diagnostic.mismatch_message = if owner_count > 1 {
                    format!(
                        "같은 실행 범위의 작업 소유 합계 {account_total}주가 브로커 보유 {broker_quantity}주를 초과합니다. {owner_count}개 잡 사이 부족분 배분은 불명확하며 자동 감액하지 않습니다."
                    )
                } else {
                    format!(
                        "작업 소유 {account_total}주가 브로커 보유 {broker_quantity}주를 초과합니다. 외부 청산 여부를 확인해 주세요."
                    )
                };
            } else {
                position.diagnostic.mismatch_kind.clear();
                position.diagnostic.mismatch_severity.clear();
                position.diagnostic.mismatch_message.clear();
                position.diagnostic.allocation_ambiguous = false;
            }
            let semantic_changed = !mismatch_semantics_equal(&before, &position.diagnostic);
            let telemetry_changed = before.observation_id != position.diagnostic.observation_id
                || before.observation_kind != position.diagnostic.observation_kind
                || before.last_observed_at != position.diagnostic.last_observed_at
                || before.last_success_observed_at != position.diagnostic.last_success_observed_at;
            if semantic_changed {
                position.diagnostic.mismatch_revision =
                    position.diagnostic.mismatch_revision.saturating_add(1);
                position.diagnostic.mismatch_updated_at = Some(observation.observed_at.clone());
                changes.semantic_job_ids.insert(job_id);
            }
            changes.telemetry_changed |= telemetry_changed;
            if previous != next {
                transitions.push((
                    job_index,
                    code,
                    next.to_string(),
                    position.diagnostic.mismatch_message.clone(),
                ));
            }
        }
    }

    for (job_index, code, status, message) in transitions {
        let level = if matches!(status.as_str(), "confirmed" | "scope_unavailable") {
            "error"
        } else {
            "warning"
        };
        let kind = if status == "clear" {
            "ownership_mismatch_recovered"
        } else {
            "ownership_mismatch"
        };
        super::push_event(
            &mut workspace.jobs[job_index].events,
            super::new_event(
                kind,
                level,
                Some(&code),
                None,
                if status == "clear" {
                    "브로커 성공 관측에서 작업 소유 합계 불일치가 해소되었습니다.".to_string()
                } else {
                    message
                },
                false,
                None,
            ),
        );
    }
    changes
}

pub(super) fn confirmed_ownership_mismatch(job: &WatchBotPersistedJob, code: &str) -> Option<String> {
    job.ownership.positions.get(&normalized_code(code)).and_then(|position| {
        (position.diagnostic.mismatch_status == "confirmed").then(|| {
            let message = if position.diagnostic.mismatch_message.is_empty() { &position.diagnostic.message } else { &position.diagnostic.mismatch_message };
            format!("OWNERSHIP_MISMATCH: {message}")
        })
    })
}

pub(super) fn ownership_ready(job: &WatchBotPersistedJob) -> bool {
    job.config.dry_run || job.ownership.status == OWNERSHIP_READY
}

/// Account holdings may include manual trades or another job. They are a
/// broker-side ceiling only; the job-owned checkpoint is always the source of
/// the requested SELL quantity.
pub(super) fn sell_quantity_ceiling(job_owned: u64, broker_available: u64) -> u64 {
    job_owned.min(broker_available)
}

fn position_scope_problem(
    position: &WatchBotOwnedPosition,
    currency: &str,
    provider: &str,
    profile: &str,
    account: &str,
) -> Option<(&'static str, &'static str, String)> {
    if !provenance_is_authoritative(&position.provenance_source)
        || !ownership_scope_complete(
            &position.provider,
            &position.profile,
            &position.account,
            currency,
        )
    {
        return Some((
            "ownership_scope_unknown",
            "scope_unknown",
            "소유 계좌 미확인 · 자동 주문 차단"
                .to_string(),
        ));
    }
    if !scope_matches(
        &position.provider,
        &position.profile,
        &position.account,
        provider,
        profile,
        account,
    ) {
        return Some((
            "execution_scope_mismatch",
            "scope_mismatch",
            "보유 계좌와 작업 계좌 불일치 · 매수·매도 차단"
                .to_string(),
        ));
    }
    None
}

pub(super) fn execution_scope_block_reason(
    job: &WatchBotPersistedJob,
    currency: &str,
    provider: &str,
    profile: &str,
    account: &str,
) -> Option<String> {
    for position in job.ownership.positions.values() {
        if position_owned_quantity(position) == 0 {
            continue;
        }
        if let Some((_, _, message)) =
            position_scope_problem(position, currency, provider, profile, account)
        {
            return Some(message);
        }
    }
    for fill in job
        .fills
        .iter()
        .filter(|fill| fill_is_active_owned_intent(fill))
    {
        if !ownership_scope_complete(&fill.provider, &fill.profile, &fill.account, currency)
            || !scope_matches(
                &fill.provider,
                &fill.profile,
                &fill.account,
                provider,
                profile,
                account,
            )
        {
            return Some(
                "미결 주문 계좌와 작업 계좌 불일치 · 매수·매도 차단"
                    .to_string(),
            );
        }
    }
    None
}

pub(super) fn ownership_issue_summaries(job: &WatchBotPersistedJob) -> Vec<WatchBotOwnershipIssue> {
    let currency = job_currency(job);
    let mut issues = Vec::new();
    for (code, position) in &job.ownership.positions {
        let quantity = position_owned_quantity(position);
        let mut append = |kind: String,
                          severity: String,
                          status: String,
                          message: String,
                          updated_at: Option<String>| {
            issues.push(WatchBotOwnershipIssue {
                stock_code: code.clone(),
                kind,
                severity,
                status,
                message,
                provenance_source: position.provenance_source.clone(),
                provider: position.provider.clone(),
                profile: position.profile.clone(),
                account: position.account.clone(),
                job_owned_quantity: quantity,
                account_owned_total: position.diagnostic.account_owned_total,
                broker_quantity: position.diagnostic.broker_quantity,
                allocation_ambiguous: position.diagnostic.allocation_ambiguous,
                performance_discontinuity: position.diagnostic.performance_discontinuity,
                last_operator_adjustment: position.diagnostic.last_operator_adjustment.clone(),
                updated_at,
            });
        };
        let derived_unknown = quantity > 0
            && (!provenance_is_authoritative(&position.provenance_source)
                || !ownership_scope_complete(
                    &position.provider,
                    &position.profile,
                    &position.account,
                    &currency,
                ));
        if derived_unknown {
            append(
                "ownership_scope_unknown".to_string(),
                "high".to_string(),
                "scope_unknown".to_string(),
                "소유 계좌 확인 후 자동 보호·주문 재개"
                    .to_string(),
                position.diagnostic.scope_updated_at.clone(),
            );
        } else {
            let legacy_scope_annotation = quantity > 0
                && matches!(
                    position.diagnostic.kind.as_str(),
                    "ownership_scope_unknown"
                        | "ownership_scope_unavailable"
                        | "execution_scope_mismatch"
                );
            if quantity == 0
                || (position.diagnostic.scope_status == "authoritative" && !legacy_scope_annotation)
            {
                // Nothing active on the scope axis.
            } else {
                append(
                    if position.diagnostic.scope_kind.is_empty() {
                        if legacy_scope_annotation {
                            position.diagnostic.kind.clone()
                        } else {
                            "ownership_scope_unknown".to_string()
                        }
                    } else {
                        position.diagnostic.scope_kind.clone()
                    },
                    if position.diagnostic.scope_severity.is_empty() {
                        "high".to_string()
                    } else {
                        position.diagnostic.scope_severity.clone()
                    },
                    if position.diagnostic.scope_status == "authoritative"
                        && legacy_scope_annotation
                    {
                        "scope_mismatch".to_string()
                    } else {
                        position.diagnostic.scope_status.clone()
                    },
                    if position.diagnostic.scope_message.is_empty() && legacy_scope_annotation {
                        position.diagnostic.message.clone()
                    } else {
                        position.diagnostic.scope_message.clone()
                    },
                    position.diagnostic.scope_updated_at.clone(),
                );
            }
        }
        if quantity > 0 && position.diagnostic.mismatch_status != "clear" {
            let legacy_mismatch_annotation =
                position.diagnostic.kind == "ownership_quantity_mismatch";
            append(
                if position.diagnostic.mismatch_kind.is_empty() {
                    "ownership_quantity_mismatch".to_string()
                } else {
                    position.diagnostic.mismatch_kind.clone()
                },
                if position.diagnostic.mismatch_severity.is_empty() {
                    if position.diagnostic.mismatch_status == "confirmed" {
                        "high".to_string()
                    } else {
                        "warning".to_string()
                    }
                } else {
                    position.diagnostic.mismatch_severity.clone()
                },
                position.diagnostic.mismatch_status.clone(),
                if position.diagnostic.mismatch_message.is_empty() && legacy_mismatch_annotation {
                    position.diagnostic.message.clone()
                } else {
                    position.diagnostic.mismatch_message.clone()
                },
                position.diagnostic.mismatch_updated_at.clone(),
            );
        }
        if !position.diagnostic.kind.is_empty()
            && !matches!(
                position.diagnostic.kind.as_str(),
                "ownership_scope_unknown"
                    | "ownership_scope_unavailable"
                    | "execution_scope_mismatch"
                    | "ownership_quantity_mismatch"
                    | "operator_adjustment"
            )
        {
            append(
                position.diagnostic.kind.clone(),
                position.diagnostic.severity.clone(),
                "active".to_string(),
                position.diagnostic.message.clone(),
                position.diagnostic.updated_at.clone(),
            );
        }
    }
    issues.sort_by(|left, right| {
        left.stock_code
            .cmp(&right.stock_code)
            .then_with(|| left.kind.cmp(&right.kind))
    });
    issues
}

pub(super) fn admit_ownership_symbol(
    job: &mut WatchBotPersistedJob,
    data_root: &str,
    money: WatchBotMoney,
    symbol: &str,
    decision: &str,
    quantity: Option<u64>,
    avg_entry_price: Option<f64>,
    provider: &str,
    profile: &str,
    account: &str,
    confirm_scope: bool,
) -> Result<bool, String> {
    if job.config.dry_run {
        return Err("모의 작업은 소유권 승인 대상 아님".to_string());
    }
    let code = normalized_code(symbol);
    let legacy_admission = job.ownership.status == OWNERSHIP_ADMISSION_REQUIRED
        && job
            .ownership
            .ambiguous_symbols
            .iter()
            .any(|candidate| candidate.eq_ignore_ascii_case(&code));
    let ready_adjustment =
        job.ownership.status == OWNERSHIP_READY && job.ownership.positions.contains_key(&code);
    if !legacy_admission && !ready_adjustment {
        return Err(format!("소유권 승인 대상 종목이 아닙니다: {code}"));
    }
    if job.fills.iter().any(|fill| {
        fill_is_active_owned_intent(fill) && fill.stock_code.eq_ignore_ascii_case(&code)
    }) {
        return Err(
            "미체결·부분체결·결과 미확정 주문이 끝나기 전에는 소유권을 바꿀 수 없습니다."
                .to_string(),
        );
    }
    let decision = decision.trim().to_ascii_lowercase();
    if decision == "reassign_owned" || decision == "reassign-owned" {
        return Err(
            "새 계좌 보유 미확인 · 계좌 변경 거부"
                .to_string(),
        );
    }
    if decision == "owned" && ready_adjustment {
        let position = &job.ownership.positions[&code];
        if !scope_matches(
            &position.provider,
            &position.profile,
            &position.account,
            provider,
            profile,
            account,
        ) {
            return Err(
                "기존 보유 계좌와 같을 때만 확인 가능"
                    .to_string(),
            );
        }
    }
    let before_quantity = job.ownership.positions.get(&code).map(position_owned_quantity).unwrap_or_default();
    let mut changed = false;
    match decision.as_str() {
        "not_owned" | "not-owned" => {
            if let Some(position) = job.ownership.positions.get_mut(&code) {
                let before_quantity = position_owned_quantity(position);
                if before_quantity == 0 {
                    return Ok(false);
                }
                let preserved_average = position.accounting.strategy_avg_entry_price;
                let adjustment = WatchBotOwnershipAdjustment {
                    stock_code: code.clone(),
                    decision: "not_owned".to_string(),
                    before_quantity,
                    after_quantity: 0,
                    preserved_avg_entry_price: preserved_average,
                    previous_provider: position.provider.clone(),
                    previous_profile: position.profile.clone(),
                    previous_account: position.account.clone(),
                    next_provider: position.provider.clone(),
                    next_profile: position.profile.clone(),
                    next_account: position.account.clone(),
                    adjusted_at: now_rfc3339(),
                };
                position.accounting.strategy_qty = Some(0);
                position.accounting.strategy_avg_entry_price = None;
                position.accounting.strategy_cost_amount = Some(0);
                position.accounting.strategy_market_value = Some(0);
                position.accounting.strategy_unrealized_pnl = Some(0);
                position.runtime.strategy_qty = Some(0);
                position.runtime.strategy_avg_entry_price = None;
                position.runtime.strategy_cost_amount = Some(0);
                position.runtime.strategy_market_value = Some(0);
                position.runtime.strategy_unrealized_pnl = Some(0);
                position.diagnostic.kind.clear();
                position.diagnostic.severity.clear();
                position.diagnostic.message.clear();
                position.diagnostic.mismatch_status = "clear".to_string();
                position.diagnostic.mismatch_kind.clear();
                position.diagnostic.mismatch_severity.clear();
                position.diagnostic.mismatch_message.clear();
                position.diagnostic.account_owned_total = None;
                position.diagnostic.broker_quantity = None;
                position.diagnostic.allocation_ambiguous = false;
                position.diagnostic.performance_discontinuity = true;
                position.diagnostic.last_operator_adjustment = Some(adjustment.clone());
                position.diagnostic.adjustment_history.push(adjustment);
                position.diagnostic.revision = position.diagnostic.revision.saturating_add(1);
                let now = now_rfc3339();
                apply_position_scope_axis(position, 0, None, &now);
                position.diagnostic.updated_at = Some(now.clone());
                position.updated_at = Some(now);
                changed = true;
            }
        }
        "owned" => {
            if !confirm_scope {
                return Err("소유 승인에는 계좌 확인 필요".to_string());
            }
            if !ownership_scope_complete(provider, profile, account, money.currency) {
                return Err(
                    "선택한 증권사 계좌 확인 불가"
                        .to_string(),
                );
            }
            let existing = job.ownership.positions.get(&code).cloned();
            let current_quantity = existing
                .as_ref()
                .map(position_owned_quantity)
                .unwrap_or_default();
            let quantity = quantity
                .or((current_quantity > 0).then_some(current_quantity))
                .filter(|value| *value > 0)
                .ok_or_else(|| {
                    "작업 소유 승인에는 1주 이상의 작업 소유 수량이 필요합니다.".to_string()
                })?;
            if ready_adjustment && quantity > current_quantity {
                return Err(
                    "확정된 작업 소유 수량은 늘릴 수 없습니다.".to_string(),
                );
            }
            let existing_average = existing
                .as_ref()
                .and_then(|position| position.accounting.strategy_avg_entry_price);
            let avg_entry_price = if ready_adjustment {
                let existing_average = existing_average
                    .filter(|value| value.is_finite() && *value > 0.0)
                    .ok_or_else(|| {
                        "저장된 평균 진입가가 없어 소유 수량을 조정할 수 없습니다.".to_string()
                    })?;
                if avg_entry_price.is_some_and(|requested| {
                    !requested.is_finite() || (requested - existing_average).abs() > 1e-9
                }) {
                    return Err(
                        "확정된 소유 종목의 평균 진입가는 바꿀 수 없습니다. 평균 진입가를 비우거나 기존 값을 그대로 보내 주세요."
                            .to_string(),
                    );
                }
                existing_average
            } else {
                avg_entry_price
                    .filter(|value| value.is_finite() && *value > 0.0)
                    .ok_or_else(|| {
                        "처음 작업 소유를 승인할 때는 0보다 큰 평균 진입가가 필요합니다.".to_string()
                    })?
            };
            if ready_adjustment
                && quantity == current_quantity
                && existing.as_ref().is_some_and(|position| {
                    position.diagnostic.scope_status == "authoritative"
                        && position.diagnostic.mismatch_status != "clear"
                })
            {
                return Err(
                    "보유 수량 불일치 · 작업 소유 수량 감액 또는 소유 해제 필요"
                        .to_string(),
                );
            }
            if ready_adjustment
                && quantity == current_quantity
                && existing.as_ref().is_some_and(|position| {
                    provenance_is_authoritative(&position.provenance_source)
                        && position.diagnostic.scope_status == "authoritative"
                        && position.diagnostic.mismatch_status == "clear"
                        && position.diagnostic.kind.is_empty()
                })
            {
                return Ok(false);
            }
            let mut accounting = existing
                .as_ref()
                .map(|position| position.accounting.clone())
                .unwrap_or_else(|| empty_accounting_row(job, &code));
            if let Some(runtime) = job
                .stocks
                .iter()
                .find(|row| row.code.eq_ignore_ascii_case(&code))
            {
                accounting.name = runtime.name.clone();
                accounting.exchange = runtime.exchange.clone();
                accounting.exchange_name = runtime.exchange_name.clone();
                accounting.strategy_realized_pnl = runtime.strategy_realized_pnl;
                accounting.strategy_cost_reserve = runtime.strategy_cost_reserve;
                accounting.strategy_closed_trades = runtime.strategy_closed_trades;
                accounting.strategy_winning_trades = runtime.strategy_winning_trades;
                accounting.strategy_losing_trades = runtime.strategy_losing_trades;
            }
            let average_ledger = money.to_ledger(avg_entry_price);
            accounting.strategy_qty = Some(quantity);
            // An admitted quantity has no known acquisition 과표 (AU-W-COST-F4).
            accounting.strategy_tax_basis = None;
            accounting.strategy_avg_entry_price = Some(avg_entry_price);
            accounting.strategy_cost_amount = Some(average_ledger.saturating_mul(quantity));
            if let Some(price) = accounting
                .last_price
                .filter(|value| value.is_finite() && *value > 0.0)
            {
                refresh_strategy_row_metrics(&mut accounting, price, money);
            }
            let mut runtime = existing
                .as_ref()
                .map(|position| position.runtime.clone())
                .or_else(|| {
                    job.stocks
                        .iter()
                        .find(|row| row.code.eq_ignore_ascii_case(&code))
                        .cloned()
                })
                .unwrap_or_else(|| accounting.clone());
            overwrite_accounting_fields(&mut runtime, &accounting);
            let descriptor = stock_descriptor(job, &runtime);
            let mut diagnostic = existing
                .as_ref()
                .map(|position| position.diagnostic.clone())
                .unwrap_or_default();
            diagnostic.kind.clear();
            diagnostic.severity.clear();
            diagnostic.message.clear();
            diagnostic.mismatch_status = "clear".to_string();
            diagnostic.mismatch_kind.clear();
            diagnostic.mismatch_severity.clear();
            diagnostic.mismatch_message.clear();
            diagnostic.account_owned_total = None;
            diagnostic.broker_quantity = None;
            diagnostic.allocation_ambiguous = false;
            diagnostic.first_suspected_at = None;
            diagnostic.consecutive_confirmations = 0;
            if ready_adjustment && quantity < current_quantity {
                diagnostic.performance_discontinuity = true;
                let current = existing.as_ref().expect("READY position");
                let adjustment = WatchBotOwnershipAdjustment {
                    stock_code: code.clone(),
                    decision: "reduce_owned".to_string(),
                    before_quantity: current_quantity,
                    after_quantity: quantity,
                    preserved_avg_entry_price: Some(avg_entry_price),
                    previous_provider: current.provider.clone(),
                    previous_profile: current.profile.clone(),
                    previous_account: current.account.clone(),
                    next_provider: current.provider.clone(),
                    next_profile: current.profile.clone(),
                    next_account: current.account.clone(),
                    adjusted_at: now_rfc3339(),
                };
                diagnostic.last_operator_adjustment = Some(adjustment.clone());
                diagnostic.adjustment_history.push(adjustment);
            }
            diagnostic.revision = diagnostic.revision.saturating_add(1);
            diagnostic.updated_at = Some(now_rfc3339());
            let mut replacement = WatchBotOwnedPosition {
                stock: descriptor,
                accounting,
                runtime,
                instrument_generation: current_generation(data_root, &code, &now_rfc3339()),
                provider: existing
                    .as_ref()
                    .map(|position| position.provider.clone())
                    .unwrap_or_else(|| normalized_provider(provider)),
                profile: existing
                    .as_ref()
                    .map(|position| position.profile.clone())
                    .unwrap_or_else(|| normalized_profile(profile)),
                account: existing
                    .as_ref()
                    .map(|position| position.account.clone())
                    .unwrap_or_else(|| super::normalize_account_scope(account)),
                provenance_source: existing
                    .as_ref()
                    .filter(|position| provenance_is_authoritative(&position.provenance_source))
                    .map(|position| position.provenance_source.clone())
                    .unwrap_or_else(|| PROVENANCE_OPERATOR_CONFIRMED.to_string()),
                diagnostic,
                original_venue: job
                    .config
                    .stocks
                    .iter()
                    .find(|stock| stock.code.eq_ignore_ascii_case(&code))
                    .map(|stock| stock.exchange.clone())
                    .filter(|value| !value.trim().is_empty()),
                updated_at: Some(now_rfc3339()),
                ..WatchBotOwnedPosition::default()
            };
            let scope_updated_at = now_rfc3339();
            apply_position_scope_axis(&mut replacement, quantity, None, &scope_updated_at);
            job.ownership.positions.insert(code.clone(), replacement);
            changed = true;
        }
        _ => return Err("작업 소유 여부를 선택해야 합니다.".to_string()),
    }
    if changed {
        if let Some(position) = job.ownership.positions.get_mut(&code) {
            let before = if legacy_admission && position.runtime.protect.peak.is_none() { 0 } else { before_quantity };
            super::protect_ledger::ownership_quantity_changed(&mut position.runtime, before, chrono::Utc::now().timestamp(), &job.fills);
            position.accounting.protect = position.runtime.protect.clone();
            if let Some(row) = job.stocks.iter_mut().find(|r| r.code.eq_ignore_ascii_case(&code)) {
                row.protect = position.runtime.protect.clone();
            }
        }
    }
    if legacy_admission {
        job.ownership
            .ambiguous_symbols
            .retain(|candidate| !candidate.eq_ignore_ascii_case(&code));
        if job.ownership.ambiguous_symbols.is_empty() {
            job.ownership.status = OWNERSHIP_READY.to_string();
            sync_job_runtime(job, data_root);
            reconcile_job_ownership(job, money);
        }
        changed = true;
    }
    if changed {
        sync_operator_adjustment_derived_state(job, money);
        job.ownership.updated_at = Some(now_rfc3339());
    }
    Ok(changed)
}

fn sync_operator_adjustment_derived_state(job: &mut WatchBotPersistedJob, money: WatchBotMoney) {
    for (code, position) in &job.ownership.positions {
        let row = if let Some(row) = job
            .stocks
            .iter_mut()
            .find(|row| row.code.eq_ignore_ascii_case(code))
        {
            row
        } else {
            let mut row = position.runtime.clone();
            if row.code.trim().is_empty() {
                row.code = code.clone();
            }
            job.stocks.push(row);
            job.stocks.last_mut().expect("just inserted runtime row")
        };
        overwrite_accounting_fields(row, &position.accounting);
    }
    let derived =
        super::rebuild_job_performance(job.performance.clone(), &job.stocks, &job.account, money);
    job.performance = derived;
    // Operator re-attribution is not a trade. The API/display performance may
    // reflect the adjusted effective position, while the durable ownership
    // checkpoint keeps cash changes exclusive to folded terminal fills and
    // never stores mark-to-market position value.
    recompute_base_performance(job);
}

pub(super) fn ownership_adjustment_history(
    job: &WatchBotPersistedJob,
) -> Vec<WatchBotOwnershipAdjustment> {
    let mut history = job
        .ownership
        .positions
        .iter()
        .flat_map(|(code, position)| {
            let adjustments = if position.diagnostic.adjustment_history.is_empty() {
                position
                    .diagnostic
                    .last_operator_adjustment
                    .iter()
                    .cloned()
                    .collect::<Vec<_>>()
            } else {
                position.diagnostic.adjustment_history.clone()
            };
            adjustments.into_iter().map(|mut adjustment| {
                if adjustment.stock_code.is_empty() {
                    adjustment.stock_code = code.clone();
                }
                adjustment
            })
        })
        .collect::<Vec<_>>();
    history.sort_by(|left, right| right.adjusted_at.cmp(&left.adjusted_at));
    history
}

pub(super) fn sync_job_runtime(job: &mut WatchBotPersistedJob, data_root: &str) {
    if job.config.dry_run || job.ownership.status != OWNERSHIP_READY {
        return;
    }
    let now = now_rfc3339();
    let active_codes = job
        .fills
        .iter()
        .filter(|fill| fill_is_active_owned_intent(fill))
        .map(|fill| normalized_code(&fill.stock_code))
        .collect::<BTreeSet<_>>();
    for row in &job.stocks {
        let code = normalized_code(&row.code);
        if code.is_empty()
            || (!job.ownership.positions.contains_key(&code)
                && row.strategy_qty.unwrap_or_default() == 0
                && !active_codes.contains(&code))
        {
            continue;
        }
        let accounting = job
            .ownership
            .positions
            .get(&code)
            .map(|position| position.accounting.clone())
            .unwrap_or_else(|| empty_accounting_row(job, &code));
        let descriptor = stock_descriptor(job, row);
        let position = job
            .ownership
            .positions
            .entry(code.clone())
            .or_insert_with(|| WatchBotOwnedPosition {
                stock: descriptor.clone(),
                accounting: accounting.clone(),
                runtime: WatchBotStockRuntime { last_explain: None, ..row.clone() },
                ..WatchBotOwnedPosition::default()
            });
        position.stock = descriptor;
        position.runtime = row.clone();
        // The decision record is a live diagnostic of the stock row only: not copied
        // into (nor persisted with) the ownership checkpoint.
        position.runtime.last_explain = None;
        position.instrument_generation = position
            .instrument_generation
            .or_else(|| current_generation(data_root, &code, &now));
        if let Some(fill) = job
            .fills
            .iter()
            .filter(|fill| fill.stock_code.eq_ignore_ascii_case(&code))
            .max_by_key(|fill| fill_timestamp(fill))
        {
            update_position_provenance(position, fill);
        }
        position.updated_at = Some(now.clone());
    }
    job.ownership.performance.day_start_equity = job.performance.day_start_equity;
    job.ownership.performance.day_start_date = job.performance.day_start_date.clone();
    job.ownership.performance.peak_equity = job.performance.peak_equity;
    job.ownership.performance.consecutive_losses = job.performance.consecutive_losses;
    job.ownership.updated_at = Some(now);
}

pub(super) fn compact_fill_history(job: &mut WatchBotPersistedJob) {
    let mut terminal_count = 0usize;
    job.fills.retain(|fill| {
        if fill_is_active_owned_intent(fill)
            || fill.broker_stop_intent.as_ref().is_some_and(|child| child.unresolved())
            || fill.buy_slot.as_ref().is_some_and(|slot| slot.state == super::model::WatchBotBuySlotState::Reserved) {
            return true;
        }
        terminal_count += 1;
        terminal_count <= MAX_FILLS_PER_JOB
    });
    let retained = job.fills.iter().map(fill_key).collect::<BTreeSet<_>>();
    job.ownership
        .compacted_fill_ids
        .retain(|key| retained.contains(key));
}

#[cfg(test)]
mod tests {
    use super::*;

    fn live_job() -> WatchBotPersistedJob {
        serde_json::from_value(serde_json::json!({
            "currency": "KRW",
            "money_scale": 1,
            "config": {
                "id": "owned",
                "name": "owned",
                "strategy_name": "owned",
                "dry_run": false,
                "paper_starting_cash": 1000000,
                "stocks": [{"code": "005930", "name": "삼성전자", "exchange": "kospi"}]
            },
            "performance": {"initial_capital": 1000000, "cash_balance": 1000000},
            "stocks": [{"code": "005930", "name": "삼성전자", "exchange": "kospi"}]
        }))
        .unwrap()
    }

    fn terminal_fill(id: &str, side: &str, quantity: u64) -> WatchBotFill {
        WatchBotFill {
            id: id.to_string(),
            timestamp: format!("2026-08-29T00:00:{:02}+00:00", quantity % 60),
            stock_code: "005930".to_string(),
            side: side.to_string(),
            quantity,
            price: 10_000,
            gross_amount: Some(quantity * 10_000),
            amount: quantity * 10_000,
            submitted_quantity: Some(quantity),
            remaining_quantity: Some(0),
            reconciliation_status: Some("filled".to_string()),
            ..WatchBotFill::default()
        }
    }

    #[test]
    fn terminal_history_compacts_without_losing_open_quantity() {
        let mut job = live_job();
        job.fills.push(terminal_fill("buy", "BUY", 3));
        assert!(ensure_job_ownership(
            &mut job,
            "/missing",
            WatchBotMoney::KRW
        ));
        for index in 0..=MAX_FILLS_PER_JOB {
            let mut fill = terminal_fill(&format!("closed-{index}"), "BUY", 1);
            fill.stock_code = format!("X{index:04}");
            job.fills.insert(0, fill);
        }
        fold_terminal_fills(&mut job, WatchBotMoney::KRW);
        compact_fill_history(&mut job);
        assert_eq!(
            owned_quantity_for_symbol(&job, "005930", WatchBotMoney::KRW),
            3
        );
        assert_eq!(job.fills.len(), MAX_FILLS_PER_JOB);
    }

    #[test]
    fn terminal_fold_persists_graph_and_close_evidence_to_checkpoint_and_fill() {
        let mut job = live_job();
        let mut buy = terminal_fill("buy", "BUY", 3);
        buy.timestamp = "2026-08-29T00:00:00+00:00".to_string();
        buy.graph_state_updates.insert(
            "episode".to_string(),
            serde_json::Value::String("open".to_string()),
        );
        job.fills.push(buy);
        ensure_job_ownership(&mut job, "/missing", WatchBotMoney::KRW);
        assert_eq!(
            job.ownership.positions["005930"]
                .runtime
                .graph_state
                .get("episode"),
            Some(&serde_json::Value::String("open".to_string()))
        );

        let mut sell = terminal_fill("sell", "SELL", 3);
        sell.timestamp = "2026-08-29T00:00:01+00:00".to_string();
        sell.graph_state_updates.insert(
            "episode".to_string(),
            serde_json::Value::String("closed".to_string()),
        );
        job.fills.push(sell);
        reconcile_job_ownership(&mut job, WatchBotMoney::KRW);

        assert_eq!(job.fills[1].position_qty_after, Some(0));
        assert_eq!(job.fills[1].realized_pnl, Some(0));
        assert_eq!(
            job.ownership.positions["005930"]
                .runtime
                .graph_state
                .get("episode"),
            Some(&serde_json::Value::String("closed".to_string()))
        );
    }

    #[test]
    fn wts33_late_settlement_releases_only_the_folded_reserve() {
        let mut job = live_job();
        let mut buy = terminal_fill("buy", "BUY", 3);
        buy.timestamp = "2026-08-29T00:00:00+00:00".to_string();
        job.fills.push(buy);
        ensure_job_ownership(&mut job, "/missing", WatchBotMoney::KRW);
        fold_terminal_fills(&mut job, WatchBotMoney::KRW);
        // 0.5% conservative bound of 30,000 gross.
        assert_eq!(job.fills[0].folded_cost_reserve, Some(150));
        assert_eq!(
            job.ownership.positions["005930"].accounting.strategy_cost_reserve,
            Some(150)
        );
        // A late broker settlement resolves the commission: release the bound.
        job.fills[0].fee_amount = Some(150);
        job.fills[0].tax_amount = Some(0);
        job.fills[0].cost_settled = true;
        fold_terminal_fills(&mut job, WatchBotMoney::KRW);
        assert_eq!(job.fills[0].folded_cost_reserve, Some(0));
        assert_eq!(
            job.ownership.positions["005930"].accounting.strategy_cost_reserve,
            None
        );
        assert_eq!(
            job.ownership.positions["005930"].runtime.strategy_cost_reserve,
            None
        );
        // Re-folding is idempotent (no negative reserve / double release).
        fold_terminal_fills(&mut job, WatchBotMoney::KRW);
        assert_eq!(
            job.ownership.positions["005930"].accounting.strategy_cost_reserve,
            None
        );
    }

    #[test]
    fn terminal_fill_scope_is_completed_by_the_commit_reducer() {
        let mut job = live_job();
        job.config.execution_provider = "kis".to_string();
        job.config.execution_profile = "prod".to_string();
        let mut buy = terminal_fill("scope-buy", "BUY", 1);
        buy.provider = "ls".to_string();
        buy.profile = "prod".to_string();
        buy.account = "12345678".to_string();
        job.fills.push(buy);

        ensure_job_ownership(&mut job, "/missing", WatchBotMoney::KRW);
        let job_id = job.config.id.clone();
        let mut workspace = super::super::empty_workspace(
            "default",
            "prod",
            super::super::WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
        );
        workspace.jobs.push(job);
        let changed = apply_workspace_execution_scope_diagnostics(
            &mut workspace,
            &[OwnershipExecutionScope {
                job_id,
                provider: "kis".to_string(),
                profile: "prod".to_string(),
                account: "87654321".to_string(),
                currency: "KRW".to_string(),
            }],
        );
        assert!(!changed.is_empty());
        let job = &workspace.jobs[0];
        let diagnostic = &job.ownership.positions["005930"].diagnostic;
        assert_eq!(diagnostic.scope_status, "scope_mismatch");
        assert_eq!(diagnostic.scope_kind, "execution_scope_mismatch");
        assert_eq!(diagnostic.scope_severity, "high");
        assert!(!diagnostic.scope_message.is_empty());
        assert_eq!(diagnostic.scope_revision, 1);
        let issues = ownership_issue_summaries(&job);
        assert_eq!(issues.len(), 1);
        assert_eq!(issues[0].kind, "execution_scope_mismatch");
    }

    #[test]
    fn active_intent_survives_display_cap() {
        let mut job = live_job();
        job.ownership.schema_version = OWNERSHIP_SCHEMA_VERSION;
        job.ownership.status = OWNERSHIP_READY.to_string();
        job.ownership.performance = empty_performance(&job.performance, 1_000_000);
        for index in 0..=MAX_FILLS_PER_JOB {
            job.fills
                .push(terminal_fill(&format!("terminal-{index}"), "BUY", 1));
        }
        let mut active = terminal_fill("active", "BUY", 0);
        active.client_intent_id = Some("active".to_string());
        active.submitted_quantity = Some(5);
        active.remaining_quantity = Some(5);
        active.reconciliation_status = Some("intent_persisted".to_string());
        job.fills.push(active);
        compact_fill_history(&mut job);
        assert!(job.fills.iter().any(|fill| fill.id == "active"));
        assert_eq!(job.fills.len(), MAX_FILLS_PER_JOB + 1);
    }

    #[test]
    fn capped_legacy_flat_job_can_checkpoint_without_admission() {
        let mut job = live_job();
        for index in 0..MAX_FILLS_PER_JOB {
            job.fills
                .push(terminal_fill(&format!("legacy-{index}"), "BUY", 1));
        }
        assert!(ensure_job_ownership(
            &mut job,
            "/missing",
            WatchBotMoney::KRW
        ));
        assert_eq!(job.ownership.status, OWNERSHIP_READY);
        assert_eq!(
            owned_quantity_for_symbol(&job, "005930", WatchBotMoney::KRW),
            0
        );
    }

    #[test]
    fn broker_balance_never_increases_job_owned_sell() {
        assert_eq!(sell_quantity_ceiling(3, 10), 3);
        assert_eq!(sell_quantity_ceiling(0, 10), 0);
        assert_eq!(sell_quantity_ceiling(3, 2), 2);
    }

    #[test]
    fn legacy_position_requires_and_accepts_explicit_quantity() {
        let mut job = live_job();
        job.stocks[0].strategy_qty = Some(10);
        for index in 0..MAX_FILLS_PER_JOB {
            job.fills
                .push(terminal_fill(&format!("legacy-{index}"), "BUY", 1));
        }
        ensure_job_ownership(&mut job, "/missing", WatchBotMoney::KRW);
        assert_eq!(job.ownership.status, OWNERSHIP_ADMISSION_REQUIRED);
        assert!(admit_ownership_symbol(
            &mut job,
            "/missing",
            WatchBotMoney::KRW,
            "005930",
            "owned",
            Some(3),
            Some(10_000.0),
            "kis",
            "prod",
            "12345678",
            false,
        )
        .is_err());
        admit_ownership_symbol(
            &mut job,
            "/missing",
            WatchBotMoney::KRW,
            "005930",
            "owned",
            Some(3),
            Some(10_000.0),
            "kis",
            "prod",
            "12345678",
            true,
        )
        .unwrap();
        assert_eq!(job.ownership.status, OWNERSHIP_READY);
        assert_eq!(job.stocks[0].protect.gap.as_ref().map(|g| g.reason.as_str()), Some("range_unavailable"));
        assert!(job.stocks[0].protect.exit_level.is_none());

        assert_eq!(
            owned_quantity_for_symbol(&job, "005930", WatchBotMoney::KRW),
            3
        );
        // Retained legacy display fills are checkpointed, not replayed on top.
        reconcile_job_ownership(&mut job, WatchBotMoney::KRW);
        assert_eq!(
            owned_quantity_for_symbol(&job, "005930", WatchBotMoney::KRW),
            3
        );
        assert_eq!(
            job.ownership.positions["005930"].provenance_source,
            PROVENANCE_OPERATOR_CONFIRMED
        );
        assert_eq!(job.ownership.positions["005930"].account, "12345678");
    }

    fn authoritative_position(job: &mut WatchBotPersistedJob, quantity: u64) {
        job.ownership.schema_version = OWNERSHIP_SCHEMA_VERSION;
        job.ownership.status = OWNERSHIP_READY.to_string();
        let mut position = WatchBotOwnedPosition::default();
        position.stock = job.config.stocks[0].clone();
        position.accounting = job.stocks[0].clone();
        position.accounting.strategy_qty = Some(quantity);
        position.accounting.strategy_avg_entry_price = Some(10_000.0);
        position.provider = "kis".to_string();
        position.profile = "prod".to_string();
        position.account = "12345678".to_string();
        position.provenance_source = PROVENANCE_FILL.to_string();
        position.diagnostic.scope_status = "authoritative".to_string();
        job.ownership
            .positions
            .insert("005930".to_string(), position);
    }

    #[test]
    fn provenance_authority_keeps_reserved_and_unknown_values_fail_closed() {
        assert!(provenance_is_authoritative(PROVENANCE_FILL));
        assert!(provenance_is_authoritative(PROVENANCE_OPERATOR_CONFIRMED));
        assert!(!provenance_is_authoritative(PROVENANCE_CONFIG_INFERRED));
        assert!(!provenance_is_authoritative(PROVENANCE_UNKNOWN));
        assert!(!provenance_is_authoritative("future_unrecognized_source"));
    }

    #[test]
    fn pre_schema_position_is_never_promoted_from_config_defaults() {
        let mut job = live_job();
        authoritative_position(&mut job, 3);
        job.ownership.schema_version = 1;

        assert!(ensure_job_ownership(
            &mut job,
            "/missing",
            WatchBotMoney::KRW
        ));
        let position = &job.ownership.positions["005930"];
        assert_eq!(position.provenance_source, PROVENANCE_UNKNOWN);
        assert_eq!(position.diagnostic.scope_status, "scope_unknown");
        assert!(execution_scope_block_reason(&job, "KRW", "kis", "prod", "12345678").is_some());
    }

    #[test]
    fn provider_aware_scope_and_runtime_block_are_fail_closed() {
        assert!(ownership_scope_complete("toss", "prod", "", "KRW"));
        assert!(!ownership_scope_complete("kis", "prod", "", "KRW"));

        let mut job = live_job();
        authoritative_position(&mut job, 3);
        assert!(execution_scope_block_reason(&job, "KRW", "kis", "prod", "12345678").is_none());
        assert!(
            execution_scope_block_reason(&job, "KRW", "kis", "prod", "87654321")
                .unwrap()
                .contains("계좌 불일치")
        );
    }

    #[test]
    fn scope_problem_checks_provider_profile_and_account_axes() {
        let mut job = live_job();
        authoritative_position(&mut job, 3);
        let position = &job.ownership.positions["005930"];

        assert!(position_scope_problem(position, "KRW", "kis", "prod", "12345678").is_none());
        for (provider, profile, account) in [
            ("ls", "prod", "12345678"),
            ("kis", "vps", "12345678"),
            ("kis", "prod", "87654321"),
        ] {
            let problem = position_scope_problem(position, "KRW", provider, profile, account)
                .expect("각 execution scope 축 불일치는 차단 진단이어야 한다");
            assert_eq!(problem.0, "execution_scope_mismatch");
            assert_eq!(problem.1, "scope_mismatch");
            assert!(!problem.2.is_empty());
        }
    }

    #[test]
    fn scope_delete_and_explicit_removal_share_durable_guards() {
        let mut job = live_job();
        authoritative_position(&mut job, 3);
        assert!(validate_execution_scope_change(&job, "kis", "prod", "12345678", "KRW").is_ok());
        assert!(validate_execution_scope_change(&job, "ls", "prod", "99999999", "KRW").is_err());
        assert!(validate_job_deletion(&job).is_err());
        assert!(validate_stock_removal(&job, &[]).is_err());
    }

    #[test]
    fn explicit_orphan_is_effective_only_and_never_a_new_buy_source() {
        let mut job = live_job();
        authoritative_position(&mut job, 3);
        job.config.stocks.clear();
        job.stocks.clear();
        let effective = effective_stocks_with_protected(&job);
        assert_eq!(effective.len(), 1);
        assert_eq!(effective[0].code, "005930");
        assert!(job.config.stocks.is_empty());
    }

    fn observation(
        id: &str,
        observed_at: &str,
        kind: &str,
        holdings: Option<&[(&'static str, u64)]>,
    ) -> OwnershipBrokerObservation {
        let result = match holdings {
            Some(rows) => OwnershipObservationResult::Success(
                rows.iter()
                    .map(|(code, quantity)| ((*code).to_string(), *quantity))
                    .collect(),
            ),
            None => OwnershipObservationResult::FetchFailed,
        };
        OwnershipBrokerObservation {
            scope: OwnershipScopeKey {
                provider: "kis".to_string(),
                profile: "prod".to_string(),
                account: "12345678".to_string(),
                currency: "KRW".to_string(),
            },
            observation_id: id.to_string(),
            observed_at: observed_at.to_string(),
            kind: kind.to_string(),
            result,
        }
    }

    #[test]
    fn polling_mismatch_requires_distinct_observations_and_real_time_floor() {
        let mut job = live_job();
        authoritative_position(&mut job, 3);
        let mut workspace = super::super::empty_workspace(
            "default",
            "prod",
            super::super::WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
        );
        workspace.jobs.push(job);

        assert!(!apply_workspace_ownership_observations(
            &mut workspace,
            &[observation(
                "event-1",
                "2026-08-29T00:00:00+00:00",
                "order_fill",
                Some(&[]),
            )],
        )
        .semantic_job_ids
        .is_empty());
        let diagnostic = &workspace.jobs[0].ownership.positions["005930"].diagnostic;
        assert_eq!(diagnostic.mismatch_status, "suspected");
        assert_eq!(diagnostic.consecutive_confirmations, 0);

        apply_workspace_ownership_observations(
            &mut workspace,
            &[observation(
                "poll-1",
                "2026-08-29T00:00:01+00:00",
                "polling",
                Some(&[]),
            )],
        );
        let diagnostic = &workspace.jobs[0].ownership.positions["005930"].diagnostic;
        assert_eq!(diagnostic.mismatch_status, "suspected");
        assert_eq!(diagnostic.consecutive_confirmations, 1);

        apply_workspace_ownership_observations(
            &mut workspace,
            &[observation(
                "poll-2",
                "2026-08-29T00:01:02+00:00",
                "polling",
                Some(&[]),
            )],
        );
        let diagnostic = &workspace.jobs[0].ownership.positions["005930"].diagnostic;
        assert_eq!(diagnostic.mismatch_status, "confirmed");
        assert_eq!(diagnostic.broker_quantity, Some(0));
        assert!(confirmed_ownership_mismatch(&workspace.jobs[0], "005930").is_some());

        let confirmed_revision = diagnostic.mismatch_revision;
        let stable = apply_workspace_ownership_observations(
            &mut workspace,
            &[observation(
                "poll-3-stable",
                "2026-08-29T00:02:03+00:00",
                "polling",
                Some(&[]),
            )],
        );
        assert!(stable.semantic_job_ids.is_empty());
        assert!(stable.telemetry_changed);
        let diagnostic = &workspace.jobs[0].ownership.positions["005930"].diagnostic;
        assert_eq!(diagnostic.mismatch_status, "confirmed");
        assert_eq!(diagnostic.consecutive_confirmations, 2);
        assert_eq!(diagnostic.mismatch_revision, confirmed_revision);
        assert_eq!(diagnostic.observation_id.as_deref(), Some("poll-3-stable"));

        assert!(apply_workspace_ownership_observations(
            &mut workspace,
            &[observation(
                "stale-clear",
                "2026-08-29T00:00:30+00:00",
                "polling",
                Some(&[("005930", 3)]),
            )],
        )
        .semantic_job_ids
        .is_empty());
        assert_eq!(
            workspace.jobs[0].ownership.positions["005930"]
                .diagnostic
                .mismatch_status,
            "confirmed"
        );

        let revision = workspace.jobs[0].ownership.positions["005930"]
            .diagnostic
            .mismatch_revision;
        let event_count = workspace.jobs[0].events.len();
        assert!(apply_workspace_ownership_observations(
            &mut workspace,
            &[observation(
                "failed",
                "2026-08-29T00:02:10+00:00",
                "polling",
                None,
            )],
        )
        .semantic_job_ids
        .is_empty());
        let diagnostic = &workspace.jobs[0].ownership.positions["005930"].diagnostic;
        assert_eq!(diagnostic.mismatch_revision, revision);
        assert_eq!(workspace.jobs[0].events.len(), event_count);

        apply_workspace_ownership_observations(
            &mut workspace,
            &[observation(
                "poll-clear",
                "2026-08-29T00:03:10+00:00",
                "polling",
                Some(&[("005930", 3)]),
            )],
        );
        assert_eq!(
            workspace.jobs[0].ownership.positions["005930"]
                .diagnostic
                .mismatch_status,
            "clear"
        );
        assert_eq!(
            workspace.jobs[0]
                .events
                .iter()
                .filter(|event| event.kind == "ownership_mismatch_recovered")
                .count(),
            1
        );
    }

    #[test]
    fn scope_and_broker_mismatch_axes_survive_together_for_stopped_jobs() {
        let mut active = live_job();
        active.config.id = "active".to_string();
        authoritative_position(&mut active, 3);
        let mut stopped = live_job();
        stopped.config.id = "stopped".to_string();
        stopped.config.enabled = false;
        stopped.runtime.status = "stopped".to_string();
        authoritative_position(&mut stopped, 3);
        let mut workspace = super::super::empty_workspace(
            "default",
            "prod",
            super::super::WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
        );
        workspace.jobs = vec![active, stopped];
        let scopes = vec![
            OwnershipExecutionScope {
                job_id: "active".to_string(),
                provider: "kis".to_string(),
                profile: "prod".to_string(),
                account: "12345678".to_string(),
                currency: "KRW".to_string(),
            },
            OwnershipExecutionScope {
                job_id: "stopped".to_string(),
                provider: "kis".to_string(),
                profile: "prod".to_string(),
                account: "87654321".to_string(),
                currency: "KRW".to_string(),
            },
        ];

        assert!(!apply_workspace_execution_scope_diagnostics(&mut workspace, &scopes,).is_empty());
        assert!(!apply_workspace_ownership_observations(
            &mut workspace,
            &[observation(
                "poll-both",
                "2026-08-29T01:00:00+00:00",
                "polling",
                Some(&[]),
            )],
        )
        .semantic_job_ids
        .is_empty());
        let stopped_diagnostic = &workspace.jobs[1].ownership.positions["005930"].diagnostic;
        assert_eq!(stopped_diagnostic.scope_status, "scope_mismatch");
        assert_eq!(stopped_diagnostic.scope_kind, "execution_scope_mismatch");
        assert_eq!(stopped_diagnostic.mismatch_status, "suspected");
        assert_eq!(
            stopped_diagnostic.mismatch_kind,
            "ownership_quantity_mismatch"
        );
        assert_eq!(ownership_issue_summaries(&workspace.jobs[1]).len(), 2);

        let scope_revision = stopped_diagnostic.scope_revision;
        let mismatch_revision = stopped_diagnostic.mismatch_revision;
        let event_count = workspace.jobs[1].events.len();
        assert!(apply_workspace_execution_scope_diagnostics(&mut workspace, &scopes,).is_empty());
        assert!(apply_workspace_ownership_observations(
            &mut workspace,
            &[observation(
                "poll-both",
                "2026-08-29T01:00:00+00:00",
                "polling",
                Some(&[]),
            )],
        )
        .semantic_job_ids
        .is_empty());
        let stopped_diagnostic = &workspace.jobs[1].ownership.positions["005930"].diagnostic;
        assert_eq!(stopped_diagnostic.scope_revision, scope_revision);
        assert_eq!(stopped_diagnostic.mismatch_revision, mismatch_revision);
        assert_eq!(workspace.jobs[1].events.len(), event_count);

        assert!(!apply_workspace_ownership_observations(
            &mut workspace,
            &[observation(
                "poll-clear-quantity",
                "2026-08-29T01:01:01+00:00",
                "polling",
                Some(&[("005930", 6)]),
            )],
        )
        .semantic_job_ids
        .is_empty());
        let stopped_diagnostic = &workspace.jobs[1].ownership.positions["005930"].diagnostic;
        assert_eq!(stopped_diagnostic.scope_status, "scope_mismatch");
        assert_eq!(stopped_diagnostic.mismatch_status, "clear");
        let issues = ownership_issue_summaries(&workspace.jobs[1]);
        assert_eq!(issues.len(), 1);
        assert_eq!(issues[0].kind, "execution_scope_mismatch");
    }

    #[test]
    fn workspace_sum_includes_stopped_jobs_and_never_allocates_shortage() {
        let mut first = live_job();
        first.config.id = "first".to_string();
        authoritative_position(&mut first, 3);
        let mut second = live_job();
        second.config.id = "second".to_string();
        second.config.enabled = false;
        second.runtime.status = "stopped".to_string();
        authoritative_position(&mut second, 3);
        let mut workspace = super::super::empty_workspace(
            "default",
            "prod",
            super::super::WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
        );
        workspace.jobs = vec![first, second];

        apply_workspace_ownership_observations(
            &mut workspace,
            &[observation(
                "sum-1",
                "2026-08-29T00:00:00+00:00",
                "polling",
                Some(&[("005930", 4)]),
            )],
        );
        for job in &workspace.jobs {
            let diagnostic = &job.ownership.positions["005930"].diagnostic;
            assert_eq!(diagnostic.account_owned_total, Some(6));
            assert_eq!(diagnostic.broker_quantity, Some(4));
            assert!(diagnostic.allocation_ambiguous);
            assert_eq!(diagnostic.job_owned_quantity, 3);
        }
    }

    #[test]
    fn operator_reduction_preserves_cost_basis_without_synthetic_trade_accounting() {
        let mut job = live_job();
        authoritative_position(&mut job, 3);
        job.stocks[0].last_price = Some(10_000.0);
        job.ownership
            .positions
            .get_mut("005930")
            .unwrap()
            .accounting
            .last_price = Some(10_000.0);
        let protect = crate::graph_runtime::protection::ProtectState {
            cursor_ts: Some(42), peak: Some(12000.0), trail_armed: true,
            exit_level: Some(11000.0), latched: true, ..Default::default()
        };
        job.stocks[0].protect = protect.clone();
        job.ownership.positions.get_mut("005930").unwrap().runtime.protect = protect.clone();
        let fills_before = job.fills.len();
        let cash_before = job.performance.cash_balance;
        let realized_before = job.performance.realized_pnl;
        let ownership_cash_before = job.ownership.performance.cash_balance;

        admit_ownership_symbol(
            &mut job,
            "/missing",
            WatchBotMoney::KRW,
            "005930",
            "owned",
            Some(1),
            None,
            "kis",
            "prod",
            "12345678",
            true,
        )
        .unwrap();
        let position = &job.ownership.positions["005930"];
        assert_eq!(position.accounting.strategy_qty, Some(1));
        assert_eq!(position.accounting.strategy_avg_entry_price, Some(10_000.0));
        assert_eq!(position.accounting.strategy_cost_amount, Some(10_000));
        assert!(position.diagnostic.performance_discontinuity);
        assert_eq!(position.diagnostic.adjustment_history.len(), 1);
        assert_eq!(
            position.diagnostic.adjustment_history[0].stock_code,
            "005930"
        );
        assert_eq!(job.stocks[0].strategy_qty, Some(1));
        assert_eq!(job.ownership.performance.position_value, 0);
        assert_eq!(
            job.ownership.performance.current_equity,
            job.ownership.performance.cash_balance
        );
        assert_eq!(
            job.ownership.performance.cash_balance,
            ownership_cash_before
        );
        assert!(job.performance.position_value > 0);
        assert_eq!(job.fills.len(), fills_before);
        assert_eq!(job.performance.cash_balance, cash_before);
        assert_eq!(job.performance.realized_pnl, realized_before);
        assert_eq!(serde_json::to_value(&job.stocks[0].protect).unwrap(), serde_json::to_value(protect).unwrap());
        admit_ownership_symbol(&mut job, "/missing", WatchBotMoney::KRW, "005930", "not_owned", None, None, "kis", "prod", "12345678", true).unwrap();
        assert!(job.stocks[0].protect.peak.is_none());
        assert!(job.stocks[0].protect.exit_level.is_none());
        assert!(!job.stocks[0].protect.latched);
        assert_eq!(job.stocks[0].protect.cursor_ts, Some(42));

    }

    #[test]
    fn ready_adjustment_rejects_client_cost_basis_and_cross_scope_reassignment() {
        let mut job = live_job();
        authoritative_position(&mut job, 3);
        let before = job.ownership.positions["005930"].clone();

        assert!(admit_ownership_symbol(
            &mut job,
            "/missing",
            WatchBotMoney::KRW,
            "005930",
            "owned",
            Some(2),
            Some(9_999.0),
            "kis",
            "prod",
            "12345678",
            true,
        )
        .is_err());
        assert_eq!(
            serde_json::to_value(&job.ownership.positions["005930"]).unwrap(),
            serde_json::to_value(&before).unwrap()
        );

        assert!(admit_ownership_symbol(
            &mut job,
            "/missing",
            WatchBotMoney::KRW,
            "005930",
            "owned",
            Some(3),
            None,
            "kis",
            "prod",
            "87654321",
            true,
        )
        .is_err());
        let position = &job.ownership.positions["005930"];
        assert_eq!(position.account, "12345678");
        assert_eq!(position.provenance_source, PROVENANCE_FILL);

        job.ownership
            .positions
            .get_mut("005930")
            .unwrap()
            .diagnostic
            .mismatch_status = "confirmed".to_string();
        assert!(admit_ownership_symbol(
            &mut job,
            "/missing",
            WatchBotMoney::KRW,
            "005930",
            "owned",
            Some(3),
            None,
            "kis",
            "prod",
            "12345678",
            true,
        )
        .is_err());
    }

    #[test]
    fn repeated_terminal_not_owned_is_idempotent_and_keeps_append_only_audit() {
        let mut job = live_job();
        authoritative_position(&mut job, 3);
        let fills_before = job.fills.clone();
        let cash_before = job.performance.cash_balance;
        assert!(admit_ownership_symbol(
            &mut job,
            "/missing",
            WatchBotMoney::KRW,
            "005930",
            "not_owned",
            None,
            None,
            "kis",
            "prod",
            "12345678",
            false,
        )
        .unwrap());
        let first = job.ownership.positions["005930"].diagnostic.clone();
        assert_eq!(first.adjustment_history.len(), 1);
        assert!(first.performance_discontinuity);
        assert!(ownership_issue_summaries(&job).is_empty());
        assert_eq!(ownership_adjustment_history(&job).len(), 1);

        assert!(!admit_ownership_symbol(
            &mut job,
            "/missing",
            WatchBotMoney::KRW,
            "005930",
            "not_owned",
            None,
            None,
            "kis",
            "prod",
            "12345678",
            false,
        )
        .unwrap());
        let repeated = &job.ownership.positions["005930"].diagnostic;
        assert_eq!(repeated.adjustment_history, first.adjustment_history);
        assert_eq!(
            repeated.last_operator_adjustment,
            first.last_operator_adjustment
        );
        assert!(repeated.performance_discontinuity);
        assert_eq!(job.fills.len(), fills_before.len());
        assert_eq!(
            job.fills.iter().map(|fill| &fill.id).collect::<Vec<_>>(),
            fills_before.iter().map(|fill| &fill.id).collect::<Vec<_>>()
        );
        assert_eq!(job.performance.cash_balance, cash_before);
    }

    #[test]
    fn active_intent_blocks_scope_quantity_and_not_owned_adjustments() {
        let mut job = live_job();
        authoritative_position(&mut job, 3);
        let mut active = terminal_fill("active-adjustment", "SELL", 0);
        active.client_intent_id = Some("active-adjustment".to_string());
        active.submitted_quantity = Some(1);
        active.remaining_quantity = Some(1);
        active.reconciliation_status = Some("submission_unknown".to_string());
        job.fills.push(active);
        for decision in ["owned", "not_owned"] {
            assert!(admit_ownership_symbol(
                &mut job,
                "/missing",
                WatchBotMoney::KRW,
                "005930",
                decision,
                Some(1),
                None,
                "kis",
                "prod",
                "12345678",
                true,
            )
            .is_err());
        }
    }

    #[test]
    fn bootstrap_never_converts_legacy_ownership_or_workspace_kind_mismatch() {
        let mut owned = live_job();
        owned.config.execution_profile = "paper".to_string();
        owned.config.enabled = true;
        owned.stocks[0].strategy_qty = Some(3);
        let mut workspace = super::super::empty_workspace(
            "default",
            "prod",
            super::super::WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
        );
        workspace.jobs.push(owned);
        assert!(super::super::migrate_legacy_job_execution_settings(
            &mut workspace
        ));
        assert_eq!(workspace.jobs[0].config.execution_profile, "paper");
        assert!(!workspace.jobs[0].config.enabled);
        assert_eq!(workspace.jobs[0].runtime.status, "blocked");

        let mut wrong_kind = live_job();
        wrong_kind.config.dry_run = true;
        wrong_kind.config.enabled = true;
        let mut live_workspace = super::super::empty_workspace(
            "default",
            "prod",
            super::super::WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
        );
        live_workspace.jobs.push(wrong_kind);
        super::super::migrate_legacy_job_execution_settings(&mut live_workspace);
        assert!(live_workspace.jobs[0].config.dry_run);
        assert!(!live_workspace.jobs[0].config.enabled);
        assert_eq!(live_workspace.jobs[0].runtime.status, "blocked");
    }

    fn explain_fixture() -> crate::graph_runtime::explain::SignalExplain {
        crate::graph_runtime::explain::SignalExplain {
            evaluated_bar_ts: Some(1),
            signal_action: "hold".into(),
            signal_reason: "신호 없음".into(),
            ..Default::default()
        }
    }

    #[test]
    fn the_decision_record_is_never_copied_into_the_ownership_checkpoint() {
        let mut job = live_job();
        job.fills.push(terminal_fill("explain-buy", "BUY", 1));
        job.stocks[0].last_explain = Some(explain_fixture());
        ensure_job_ownership(&mut job, "/missing", WatchBotMoney::KRW);
        let position = &job.ownership.positions["005930"];
        assert!(position.runtime.last_explain.is_none());
        assert!(position.accounting.last_explain.is_none());
        // the stock row keeps its own record, and a later sync still does not copy it
        assert!(job.stocks[0].last_explain.is_some());
        sync_job_runtime(&mut job, "/missing");
        assert!(job.ownership.positions["005930"].runtime.last_explain.is_none());
        // rebuilding the owned rows from the checkpoint does not wipe the row's record
        let mut rows = job.stocks.clone();
        rebuild_job_owned_state(&mut job, &mut rows, &HashMap::new(), WatchBotMoney::KRW);
        assert_eq!(rows[0].last_explain, Some(explain_fixture()));
    }
}
