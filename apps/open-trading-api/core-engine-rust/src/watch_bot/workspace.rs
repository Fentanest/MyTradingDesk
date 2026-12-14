//! N7-F job summaries expose the persisted quote-health snapshot. Recomputing
//! protection from last_price is rejected because it may be a candle close.
use std::collections::{BTreeMap, HashMap};

use chrono::Utc;
use serde_json::Value;

use super::analytics::downsample_equity_tail;
use super::lifecycle::now_rfc3339;
use super::sizing::{configured_stock_limit_amount_count, configured_stock_limit_ratio_count};
use super::{
    WatchBotEffectivePolicyView, WatchBotJobConfig, WatchBotJobSummary, WatchBotPersistedJob, WatchBotState, WatchBotStock, WatchBotStockRuntime,
    WatchBotWorkspaceFile, WatchBotWorkspaceSettings, EQUITY_TAIL_MAX_POINTS,
    WATCH_BOT_WORKSPACE_KIND_DRY_RUN, WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
};

#[derive(Debug, Clone, PartialEq, Eq, Hash)]
pub(super) struct WorkspaceKey {
    pub(super) user_id: String,
    pub(super) mode: String,
    pub(super) workspace_kind: String,
}

#[derive(Debug, Clone, PartialEq, Eq, Hash)]
pub(super) struct RuntimeKey {
    pub(super) workspace: WorkspaceKey,
    pub(super) job_id: String,
}

pub(super) fn job_summary(job: &WatchBotPersistedJob) -> WatchBotJobSummary {
    let stock_limit_amount_count = configured_stock_limit_amount_count(&job.config);
    let stock_limit_ratio_count = configured_stock_limit_ratio_count(&job.config);
    let money = super::resolve_job_money(&job.config.stocks).unwrap_or(super::WatchBotMoney::KRW);
    WatchBotJobSummary {
        protection: job.runtime.protection.clone(),
        currency: if job.currency.trim().is_empty() {
            money.currency.to_string()
        } else {
            job.currency.clone()
        },
        money_scale: if job.currency.trim().is_empty() {
            money.scale
        } else {
            job.money_scale.max(1)
        },
        id: job.config.id.clone(),
        name: job.config.name.clone(),
        strategy_id: job.config.strategy_id.clone(),
        strategy_name: job.config.strategy_name.clone(),
        strategy_kind: job.config.strategy_kind.clone(),
        strategy_snapshot_sha256: job.config.strategy_snapshot_sha256.clone(),
        strategy_description: builder_state_strategy_description(job.config.builder_state.as_ref()),
        strategy_tags: builder_state_strategy_tags(job.config.builder_state.as_ref()),
        strategy_params: job.config.params.clone(),
        enabled: job.config.enabled,
        dry_run: job.config.dry_run,
        auto_sell: job.config.auto_sell,
        interval_seconds: job.config.interval_seconds,
        quantity_per_trade: job.config.quantity_per_trade,
        buy_sizing_basis: job.config.buy_sizing_basis.clone(),
        buy_sizing_value: job.config.buy_sizing_value,
        sell_sizing_basis: job.config.sell_sizing_basis.clone(),
        sell_sizing_value: job.config.sell_sizing_value,
        signal_timeframe: job.config.signal_timeframe.clone(),
        us_daily_signal_timing: job.config.us_daily_signal_timing,
        position_limit_basis: job.config.position_limit_basis.clone(),
        position_limit_amount: job.config.position_limit_amount,
        position_limit_ratio_pct: job.config.position_limit_ratio_pct,
        stock_limit_amount_count,
        stock_limit_ratio_count,
        stock_limit_ratio_enabled: job.config.stocks.len() > 1,
        // F1 — 리스크 한도를 요약에 노출(통합 리스크 대시보드 headroom 계산용).
        daily_loss_limit_pct: job.config.daily_loss_limit_pct,
        max_drawdown_limit_pct: job.config.max_drawdown_limit_pct,
        consecutive_loss_limit: job.config.consecutive_loss_limit,
        max_concurrent_positions: job.config.max_concurrent_positions,
        min_cash_reserve_pct: job.config.min_cash_reserve_pct,
        risk_policy: job.config.risk_policy.clone(),
        risk_usage: job.runtime.risk_usage.clone(),
        approval_mode: job.config.approval_mode.clone(),
        allow_auto_protective_exit: job.config.allow_auto_protective_exit,
        approval_policy_version: job.config.approval_policy_version,
        approval_policy_status: super::approval::policy_status(job).to_string(),
        execution_policy: job.config.execution_policy.clone(),
        approval_candidates: job
            .approval_candidates
            .iter()
            .filter(|candidate| candidate.status == "pending")
            .cloned()
            .collect(),
        ownership_status: job.ownership.status.clone(),
        ownership_ambiguous_symbols: job.ownership.ambiguous_symbols.clone(),
        ownership_issues: super::ownership::ownership_issue_summaries(job),
        ownership_adjustment_history: super::ownership::ownership_adjustment_history(job),
        protective_stop_price: job.config.protective_stop_price,
        protective_take_profit_price: job.config.protective_take_profit_price,
        buy_halt: job.runtime.buy_halt.clone(),
        last_cycle_metrics: job.runtime.last_cycle_metrics.clone(),
        status: job.runtime.status.clone(),
        last_run_at: job.runtime.last_run_at.clone(),
        next_run_at: job.runtime.next_run_at.clone(),
        last_error: job.runtime.last_error.clone(),
        last_checkpoint_at: job.runtime.last_checkpoint_at.clone(),
        last_checkpoint_phase: job.runtime.last_checkpoint_phase.clone(),
        last_checkpoint_message: job.runtime.last_checkpoint_message.clone(),
        recovery_note: job.runtime.recovery_note.clone(),
        stock_count: job.config.stocks.len(),
        total_cycles: job.runtime.total_cycles,
        total_orders: job.runtime.total_orders,
        total_failures: job.runtime.total_failures,
        paper_starting_cash: if job.config.dry_run {
            Some(job.config.paper_starting_cash)
        } else {
            None
        },
        commission_rate_pct: job.config.commission_rate_pct,
        tax_rate_pct: job.config.tax_rate_pct,
        slippage_rate_pct: job.config.slippage_rate_pct,
        entry_allowed_after_hhmm: job.config.entry_allowed_after_hhmm.clone(),
        entry_allowed_before_hhmm: job.config.entry_allowed_before_hhmm.clone(),
        force_exit_at_hhmm: job.config.force_exit_at_hhmm.clone(),
        allow_overnight: job.config.allow_overnight,
        effective_policy: None,
        execution_provider: job.config.execution_provider.clone(),
        execution_profile: job.config.execution_profile.clone(),
        market_session: job.config.market_session.clone(),
        benchmark_resolutions: job.config.benchmark_resolutions.clone(),
        event_sources: job.runtime.event_sources.clone(),
        account: job.account.clone(),
        performance: job.performance.clone(),
        equity_tail: downsample_equity_tail(&job.equity_curve, EQUITY_TAIL_MAX_POINTS),
    }
}

/// SPL-S8-UI: expose the server's effective policy (values + sources) so the
/// screen never re-derives precedence. Uses `effective_policy::resolve` as is.
pub(super) fn effective_policy_view(
    state: &crate::state::EngineState,
    config: &WatchBotJobConfig,
) -> WatchBotEffectivePolicyView {
    let doc = if let Some(builder_state) = &config.builder_state {
        crate::graph_runtime::model::builder_policy_document(builder_state)
    } else if !config.strategy_id.trim().is_empty() {
        super::decision::load_job_strategy_doc(state, config)
    } else {
        Err("전략을 선택해야 합니다".to_string())
    };
    let resolved = doc.and_then(|doc| super::effective_policy::resolve(&doc, config));
    let (doc, policy) = match resolved {
        Ok(resolved) => resolved,
        Err(error) => {
            return WatchBotEffectivePolicyView {
                error: Some(error),
                ..WatchBotEffectivePolicyView::default()
            }
        }
    };
    let hhmm = |minutes: Option<u32>| minutes.map(|m| format!("{:02}:{:02}", m / 60, m % 60));
    let mut sources = BTreeMap::new();
    for key in [
        "allow_overnight",
        "entry_allowed_after_hhmm",
        "entry_allowed_before_hhmm",
        "force_exit_at_hhmm",
    ] {
        if let Some(source) = policy.sources.get(key) {
            sources.insert(key.to_string(), source.clone());
        }
    }
    sources
        .entry("allow_overnight".to_string())
        .or_insert_with(|| "default".to_string());
    // Same acceptance as activation/order sizing (S8-F2): one shared helper.
    // resolve() above already rejected a partial request, so Err is defensive.
    use super::effective_policy::{sizing_request_state, SizingRequestState};
    let request_state = match sizing_request_state(config) {
        Ok(state) => state,
        Err(error) => {
            return WatchBotEffectivePolicyView {
                error: Some(error.to_string()),
                ..WatchBotEffectivePolicyView::default()
            }
        }
    };
    let committed = matches!(request_state, SizingRequestState::Committed);
    // 전략 YAML `position_sizing`: 작업이 덮어써도 원본 값을 화면에 보여 주려고 항상 읽는다.
    let strategy_rule = match crate::graph_runtime::model::validate_position_sizing(&doc) {
        Ok(rule) => rule,
        // 작업 값이 확정이면 YAML 진입 크기는 주문에 쓰이지 않으므로 표시용 조회 오류는 무시한다.
        Err(_) if committed => None,
        Err(error) => {
            return WatchBotEffectivePolicyView {
                error: Some(error),
                ..WatchBotEffectivePolicyView::default()
            }
        }
    };
    let (strategy_atr_period, strategy_atr_multiplier) = match strategy_rule {
        Some(crate::graph_runtime::model::PositionSizingRule::AtrRisk { atr_period, atr_multiplier, .. }) => {
            (Some(atr_period as u64), Some(atr_multiplier))
        }
        _ => (None, None),
    };
    let strategy_sizing = strategy_rule.map(|rule| {
        use crate::graph_runtime::model::PositionSizingRule;
        let (basis, value) = match rule {
            PositionSizingRule::FixedQty(v) => ("fixed_quantity", v),
            PositionSizingRule::FixedCash(v) => ("fixed_cash", v),
            PositionSizingRule::EquityPct(v) => ("equity_pct", v),
            PositionSizingRule::CashPct(v) => ("available_cash_pct", v),
            PositionSizingRule::RiskPct(v) => ("risk_per_trade_pct", v),
            PositionSizingRule::AtrRisk { value_pct, .. } => ("atr_risk", value_pct),
        };
        (basis.to_string(), value)
    });
    let sizing_overridden_by_job = committed && strategy_sizing.is_some();
    let (basis, value, source) = if committed {
        let basis = config
            .buy_sizing_basis
            .clone()
            .unwrap_or_else(super::model::default_buy_sizing_basis);
        let value = if basis.eq_ignore_ascii_case("fixed_quantity") {
            // sizing.rs resolve_base_buy_quantity fixed-quantity branch.
            let raw = config.buy_sizing_value.unwrap_or_default();
            if raw.is_finite() && raw >= 1.0 {
                raw.round()
            } else {
                config.quantity_per_trade.unwrap_or(1).max(1) as f64
            }
        } else {
            config.buy_sizing_value.unwrap_or_default()
        };
        (Some(basis), Some(value), "request")
    } else if let Some((basis, value)) = strategy_sizing.clone() {
        (Some(basis), Some(value), "position_sizing")
    } else {
        (
            Some(super::model::default_buy_sizing_basis()),
            Some(super::model::default_quantity_per_trade() as f64),
            "default",
        )
    };
    sources.insert("buy_sizing".to_string(), source.to_string());
    let (stop_loss_basis, stop_loss_pct) = match effective_stop_loss_policy(&doc) {
        Ok(view) => view,
        Err(error) => {
            return WatchBotEffectivePolicyView {
                error: Some(error),
                ..WatchBotEffectivePolicyView::default()
            }
        }
    };
    // D540: the same merge helper the order evaluation uses (single source of truth).
    let merged = super::portfolio_risk::merge_portfolio_risk(&policy, config);
    sources.extend(merged.sources.clone());
    WatchBotEffectivePolicyView {
        max_open_positions: merged.max_open_positions,
        daily_loss_limit_pct: merged.daily_loss_limit_pct,
        max_drawdown_limit_pct: merged.max_drawdown_limit_pct,
        min_cash_reserve_pct: merged.min_cash_reserve_pct,
        volatility_target_annual_pct: merged.volatility_target_annual_pct,
        volatility_lookback_bars: merged.volatility_lookback_bars,
        volatility_max_scale: merged.volatility_max_scale,
        strategy_volatility_lookback_bars: merged.strategy_volatility_lookback_bars,
        job_volatility_lookback_bars: merged.job_volatility_lookback_bars,
        strategy_atr_period,
        strategy_atr_multiplier,
        stop_loss_basis,
        stop_loss_pct,
        allow_overnight: policy.allow_overnight,
        entry_allowed_after_hhmm: hhmm(policy.entry_after),
        entry_allowed_before_hhmm: hhmm(policy.entry_before),
        force_exit_at_hhmm: hhmm(policy.force_exit),
        buy_sizing_basis: basis,
        buy_sizing_value: value,
        strategy_buy_sizing_basis: strategy_sizing.as_ref().map(|(basis, _)| basis.clone()),
        strategy_buy_sizing_value: strategy_sizing.as_ref().map(|(_, value)| *value),
        sizing_overridden_by_job,
        sources,
        error: None,
    }
}

/// 손절 정책 보기. #127 `equity_pct` 게이트가 조용히 풀리지 않도록 누락·오타는 거절한다.
fn effective_stop_loss_policy(
    doc: &crate::parser::KisStrategy,
) -> Result<(Option<String>, Option<f64>), String> {
    let Some(stop) = doc
        .risk
        .as_ref()
        .and_then(|risk| risk.stop_loss.as_ref())
        .filter(|stop| stop.enabled)
    else {
        return Ok((None, None));
    };
    let basis = match stop.basis.as_deref() {
        None => "entry_pct",
        Some(raw) => crate::parser::normalization::canonical_stop_loss_basis(raw)
            .ok_or_else(|| "RISK_FIELD_INVALID: risk.stop_loss.basis".to_string())?,
    };
    match stop.percent {
        Some(p) if p.is_finite() && p >= 0.0 => Ok((Some(basis.to_string()), Some(p))),
        _ => Err("RISK_FIELD_INVALID: risk.stop_loss.percent".to_string()),
    }
}

fn builder_state_strategy_description(builder_state: Option<&Value>) -> Option<String> {
    builder_state
        .and_then(|value| value.get("metadata"))
        .and_then(Value::as_object)
        .and_then(|metadata| metadata.get("description"))
        .and_then(Value::as_str)
        .map(str::trim)
        .filter(|value| !value.is_empty())
        .map(ToString::to_string)
}

fn builder_state_strategy_tags(builder_state: Option<&Value>) -> Vec<String> {
    builder_state
        .and_then(|value| value.get("metadata"))
        .and_then(Value::as_object)
        .and_then(|metadata| metadata.get("tags"))
        .and_then(Value::as_array)
        .map(|items| {
            items
                .iter()
                .filter_map(Value::as_str)
                .map(str::trim)
                .filter(|value| !value.is_empty())
                .map(ToString::to_string)
                .collect()
        })
        .unwrap_or_default()
}

pub(super) fn merge_stock_runtime_rows(
    config_rows: &[WatchBotStock],
    existing_rows: Vec<WatchBotStockRuntime>,
) -> Vec<WatchBotStockRuntime> {
    let mut by_code: HashMap<String, WatchBotStockRuntime> = existing_rows
        .into_iter()
        .map(|row| (row.code.to_uppercase(), row))
        .collect();
    let mut out = Vec::with_capacity(config_rows.len());
    for stock in config_rows {
        let key = stock.code.to_uppercase();
        let mut row = by_code
            .remove(&key)
            .unwrap_or_else(|| WatchBotStockRuntime {
                code: stock.code.clone(),
                name: stock.name.clone(),
                exchange: stock.exchange.clone(),
                exchange_name: stock.exchange_name.clone(),
                ..WatchBotStockRuntime::default()
            });
        row.code = stock.code.clone();
        if !stock.name.trim().is_empty() {
            row.name = stock.name.clone();
        }
        if !stock.exchange.trim().is_empty() {
            row.exchange = stock.exchange.clone();
        }
        if !stock.exchange_name.trim().is_empty() {
            row.exchange_name = stock.exchange_name.clone();
        }
        out.push(row);
    }
    out
}

pub(super) fn normalize_watch_stocks_with_defaults(
    stocks: Vec<WatchBotStock>,
    default_limit_amount: Option<u64>,
    default_limit_ratio_pct: Option<f64>,
) -> Vec<WatchBotStock> {
    let mut out: Vec<WatchBotStock> = Vec::new();
    let mut seen = HashMap::<String, usize>::new();
    for mut stock in stocks {
        stock.code = stock.code.trim().to_string();
        stock.name = stock.name.trim().to_string();
        stock.exchange = stock.exchange.trim().to_ascii_lowercase();
        stock.exchange_name = stock.exchange_name.trim().to_string();
        stock.position_limit_amount = stock
            .position_limit_amount
            .or(default_limit_amount)
            .filter(|value| *value > 0);
        stock.position_limit_ratio_pct = stock
            .position_limit_ratio_pct
            .or(default_limit_ratio_pct)
            .map(|value| value.clamp(0.0, 100.0))
            .filter(|value| *value > 0.0);
        if stock.exchange_name.is_empty() {
            stock.exchange_name = match stock.exchange.as_str() {
                "kosdaq" => "KOSDAQ".to_string(),
                "kospi" => "KOSPI".to_string(),
                _ => String::new(),
            };
        }
        if stock.code.is_empty() {
            continue;
        }
        let key = stock.code.to_uppercase();
        if let Some(index) = seen.get(&key).copied() {
            if out[index].name.is_empty() && !stock.name.is_empty() {
                out[index].name = stock.name.clone();
            }
            if out[index].exchange.is_empty() && !stock.exchange.is_empty() {
                out[index].exchange = stock.exchange.clone();
            }
            if out[index].exchange_name.is_empty() && !stock.exchange_name.is_empty() {
                out[index].exchange_name = stock.exchange_name.clone();
            }
            if out[index].position_limit_amount.is_none() && stock.position_limit_amount.is_some() {
                out[index].position_limit_amount = stock.position_limit_amount;
            }
            if out[index].position_limit_ratio_pct.is_none()
                && stock.position_limit_ratio_pct.is_some()
            {
                out[index].position_limit_ratio_pct = stock.position_limit_ratio_pct;
            }
            continue;
        }
        seen.insert(key, out.len());
        out.push(stock);
    }
    if out.len() <= 1 {
        for stock in &mut out {
            stock.position_limit_ratio_pct = None;
        }
    }
    out
}

pub(super) fn normalize_watch_stocks(stocks: Vec<WatchBotStock>) -> Vec<WatchBotStock> {
    normalize_watch_stocks_with_defaults(stocks, None, None)
}

pub(super) fn upsert_workspace_job(
    workspace: &mut WatchBotWorkspaceFile,
    mut updated: WatchBotPersistedJob,
) -> u64 {
    let revision = next_job_state_revision(workspace);
    updated.runtime.state_revision = revision;
    if let Some(index) = workspace
        .jobs
        .iter()
        .position(|job| job.config.id == updated.config.id)
    {
        super::lifecycle::adopt_assigned_event_seqs(&workspace.jobs[index].events, &mut updated.events);
        workspace.jobs[index] = updated;
    } else {
        workspace.jobs.push(updated);
    }
    workspace
        .jobs
        .sort_by(|left, right| right.config.updated_at.cmp(&left.config.updated_at));
    revision
}

pub(super) const STALE_JOB_COMMIT_PREFIX: &str = "작업 상태가 그사이 바뀌어 저장하지 못했습니다";

fn next_job_state_revision(workspace: &mut WatchBotWorkspaceFile) -> u64 {
    let observed = workspace
        .jobs
        .iter()
        .map(|job| job.runtime.state_revision)
        .max()
        .unwrap_or_default();
    workspace.job_revision_clock = workspace.job_revision_clock.max(observed).saturating_add(1);
    workspace.job_revision_clock
}

pub(super) fn touch_workspace_job(
    workspace: &mut WatchBotWorkspaceFile,
    job_id: &str,
) -> Result<u64, String> {
    let index = workspace
        .jobs
        .iter()
        .position(|job| job.config.id == job_id)
        .ok_or_else(|| "작업을 찾을 수 없습니다".to_string())?;
    let revision = next_job_state_revision(workspace);
    workspace.jobs[index].runtime.state_revision = revision;
    Ok(revision)
}

pub(super) fn touch_all_workspace_jobs(workspace: &mut WatchBotWorkspaceFile) {
    for index in 0..workspace.jobs.len() {
        let revision = next_job_state_revision(workspace);
        workspace.jobs[index].runtime.state_revision = revision;
    }
}

pub(super) fn advance_workspace_job_revision_clock(workspace: &mut WatchBotWorkspaceFile) -> u64 {
    next_job_state_revision(workspace)
}

pub(super) fn replace_workspace_job_if_revision_matches(
    workspace: &mut WatchBotWorkspaceFile,
    expected_revision: u64,
    mut updated: WatchBotPersistedJob,
) -> Result<u64, String> {
    let job_id = updated.config.id.clone();
    let index = workspace
        .jobs
        .iter()
        .position(|job| job.config.id == job_id)
        .ok_or_else(|| {
            tracing::debug!(%job_id, expected_revision, "stale watch-job commit: job deleted");
            STALE_JOB_COMMIT_PREFIX.to_string()
        })?;
    let current_revision = workspace.jobs[index].runtime.state_revision;
    if current_revision != expected_revision {
        tracing::debug!(%job_id, expected_revision, current_revision, "stale watch-job commit");
        return Err(STALE_JOB_COMMIT_PREFIX.to_string());
    }
    preserve_independently_owned_fields(&workspace.jobs[index], &mut updated);
    super::lifecycle::adopt_assigned_event_seqs(&workspace.jobs[index].events, &mut updated.events);
    let revision = next_job_state_revision(workspace);
    updated.runtime.state_revision = revision;
    workspace.jobs[index] = updated;
    workspace
        .jobs
        .sort_by(|left, right| right.config.updated_at.cmp(&left.config.updated_at));
    Ok(revision)
}

fn preserve_independently_owned_fields(
    current: &WatchBotPersistedJob,
    updated: &mut WatchBotPersistedJob,
) {
    // Event-source supervisors own this telemetry and deliberately do not
    // invalidate evaluation CAS. Preserve their newest map on commit.
    updated.runtime.event_sources = current.runtime.event_sources.clone();

    // Observation epochs and accepted first-trade anchors are control-owned.
    // An evaluation clone may add facts only through the dedicated owner path;
    // ordinary CAS replacement must never erase or replace a current epoch.
    updated.runtime.observation_context = current.runtime.observation_context.clone();
    updated.runtime.observation_anchors = current.runtime.observation_anchors.clone();
    updated.runtime.observation_sources = current.runtime.observation_sources.clone();

    // Blocked/rejected attempt history is job-owned: keep the stored map (so
    // intermediate saves survive the final CAS commit), then fold in this
    // commit's own row transitions.
    updated.runtime.recent_blocks_by_symbol = current.runtime.recent_blocks_by_symbol.clone();
    super::lifecycle::record_cycle_block_transitions(current, updated);

    // Workspace-level reducers are the sole production owners of scope and
    // broker-observation axes. An evaluation snapshot may be older on these
    // fields even when its business revision still matches.
    for (code, current_position) in &current.ownership.positions {
        let Some(updated_position) = updated.ownership.positions.get_mut(code) else {
            continue;
        };
        let updated_quantity = updated_position.accounting.strategy_qty.unwrap_or_default();
        let source = &current_position.diagnostic;
        let target = &mut updated_position.diagnostic;
        if source.scope_revision >= target.scope_revision {
            target.scope_status = source.scope_status.clone();
            target.scope_kind = source.scope_kind.clone();
            target.scope_severity = source.scope_severity.clone();
            target.scope_message = source.scope_message.clone();
            target.scope_revision = source.scope_revision;
            target.scope_updated_at = source.scope_updated_at.clone();
        }
        target.mismatch_status = source.mismatch_status.clone();
        target.mismatch_kind = source.mismatch_kind.clone();
        target.mismatch_severity = source.mismatch_severity.clone();
        target.mismatch_message = source.mismatch_message.clone();
        target.mismatch_revision = source.mismatch_revision;
        target.mismatch_updated_at = source.mismatch_updated_at.clone();
        // Quantity belongs to the durable ownership checkpoint. A terminal
        // fill folded by this evaluation may legitimately advance it while
        // observation totals remain explicitly timestamped older telemetry.
        target.job_owned_quantity = updated_quantity;
        target.account_owned_total = source.account_owned_total;
        target.broker_quantity = source.broker_quantity;
        target.allocation_ambiguous = source.allocation_ambiguous;
        target.observation_id = source.observation_id.clone();
        target.observation_kind = source.observation_kind.clone();
        target.last_observed_at = source.last_observed_at.clone();
        target.first_suspected_at = source.first_suspected_at.clone();
        target.last_success_observed_at = source.last_success_observed_at.clone();
        target.last_terminal_fill_at = source.last_terminal_fill_at.clone();
        target.last_order_reconciled_at = source.last_order_reconciled_at.clone();
        target.consecutive_confirmations = source.consecutive_confirmations;
    }
}

pub(super) fn is_stale_job_commit_error(error: &str) -> bool {
    error.starts_with(STALE_JOB_COMMIT_PREFIX)
}

pub(super) fn sanitize_user_id(value: &str) -> String {
    let trimmed = value.trim();
    if trimmed.is_empty() {
        "default".to_string()
    } else {
        trimmed.to_string()
    }
}

pub(super) fn normalize_mode_str(value: &str) -> String {
    if value.eq_ignore_ascii_case("prod") {
        "prod".to_string()
    } else {
        "vps".to_string()
    }
}

pub(crate) fn normalize_workspace_kind(value: &str) -> String {
    if value.eq_ignore_ascii_case("live-order") || value.eq_ignore_ascii_case("live") {
        WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER.to_string()
    } else {
        WATCH_BOT_WORKSPACE_KIND_DRY_RUN.to_string()
    }
}

pub(super) fn workspace_kind_for_job(dry_run: bool) -> String {
    if dry_run {
        WATCH_BOT_WORKSPACE_KIND_DRY_RUN.to_string()
    } else {
        WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER.to_string()
    }
}

pub(super) fn workspace_key(user_id: &str, mode: &str, workspace_kind: &str) -> WorkspaceKey {
    WorkspaceKey {
        user_id: sanitize_user_id(user_id),
        mode: normalize_mode_str(mode),
        workspace_kind: normalize_workspace_kind(workspace_kind),
    }
}

pub(super) fn workspace_unavailable_reason<'a>(
    state: &'a WatchBotState,
    key: &WorkspaceKey,
    workspace_kind: &str,
) -> Option<&'a str> {
    state
        .unavailable_workspaces
        .get(key)
        .or_else(|| {
            state
                .unavailable_workspace_kinds
                .get(&normalize_workspace_kind(workspace_kind))
        })
        .map(String::as_str)
}

/// Creates an empty workspace only after bootstrap positively established that
/// no unreadable file or unenumerable subtree owns this key.
pub(super) fn available_workspace_mut<'a>(
    state: &'a mut WatchBotState,
    key: &WorkspaceKey,
    user_id: &str,
    mode: &str,
    workspace_kind: &str,
) -> Result<&'a mut WatchBotWorkspaceFile, String> {
    if let Some(reason) = workspace_unavailable_reason(state, key, workspace_kind) {
        tracing::warn!(%reason, "watch-bot workspace unavailable");
        return Err("작업 저장소를 사용할 수 없습니다".to_string());
    }
    Ok(state
        .workspaces
        .entry(key.clone())
        .or_insert_with(|| empty_workspace(user_id, mode, workspace_kind)))
}

pub(super) fn runtime_key(
    user_id: &str,
    mode: &str,
    workspace_kind: &str,
    job_id: &str,
) -> RuntimeKey {
    RuntimeKey {
        workspace: workspace_key(user_id, mode, workspace_kind),
        job_id: job_id.to_string(),
    }
}

pub(super) fn empty_workspace(
    user_id: &str,
    mode: &str,
    workspace_kind: &str,
) -> WatchBotWorkspaceFile {
    WatchBotWorkspaceFile {
        persistence_head: None,
        user_id: sanitize_user_id(user_id),
        mode: normalize_mode_str(mode),
        workspace_kind: normalize_workspace_kind(workspace_kind),
        kill_switch: false,
        settings: WatchBotWorkspaceSettings::default(),
        updated_at: now_rfc3339(),
        job_revision_clock: 0,
        jobs: Vec::new(),
        create_intents: Vec::new(),
    }
}

pub(super) fn migrate_legacy_job_execution_settings(workspace: &mut WatchBotWorkspaceFile) -> bool {
    let mut changed = false;
    let fallback_paper_starting_cash = workspace.settings.paper_starting_cash.max(1);
    let workspace_execution_profile = if normalize_workspace_kind(&workspace.workspace_kind)
        == WATCH_BOT_WORKSPACE_KIND_DRY_RUN
    {
        "paper"
    } else {
        "prod"
    };
    let expected_dry_run =
        normalize_workspace_kind(&workspace.workspace_kind) == WATCH_BOT_WORKSPACE_KIND_DRY_RUN;
    for job in &mut workspace.jobs {
        if job.config.dry_run != expected_dry_run {
            job.config.enabled = false;
            job.runtime.status = "blocked".to_string();
            job.runtime.last_error = Some(
                "저장된 가상·실전 구분이 작업 공간과 달라 작업을 멈췄습니다.".to_string(),
            );
            job.runtime.recovery_note = Some(
                "원래 작업 공간 확인 후 새 작업으로 복구".to_string(),
            );
            changed = true;
            continue;
        }
        if let Some(raw) = job.config.market_session.clone() {
            if let Some(migrated) = crate::session_evaluation::legacy_session_token(&raw) {
                if migrated != raw {
                    job.config.market_session = Some(migrated.to_string());
                    changed = true;
                }
            } else if job.config.enabled {
                job.config.enabled = false;
                job.runtime.status = "blocked".to_string();
                tracing::warn!(%raw, job = %job.config.id, "legacy market session not convertible");
                job.runtime.last_error =
                    Some("이전 작업 거래 시간 설정 변환 불가 · 비활성화".to_string());
                job.runtime.recovery_note = Some(
                    "대상 세션을 다시 선택한 뒤 시작해 주세요."
                        .to_string(),
                );
                changed = true;
            }
        } else if job.config.enabled {
            job.config.enabled = false;
            job.runtime.status = "blocked".to_string();
            job.runtime.last_error = Some(
                "이전 작업에 거래 시간 설정 없음 · 비활성화"
                    .to_string(),
            );
            job.runtime.recovery_note =
                Some("저장된 시장 세션을 명시적으로 선택한 뒤 다시 시작해 주세요.".to_string());
            changed = true;
        }
        // Dry-run never writes orders, so it can adopt the current schema
        // mechanically. Legacy live jobs remain version 0 until an operator
        // explicitly chooses automatic (preserve old behavior) or manual.
        if job.config.dry_run && job.config.approval_policy_version == 0 {
            job.config.approval_policy_version = super::approval::CURRENT_APPROVAL_POLICY_VERSION;
            changed = true;
        }
        if job.config.paper_starting_cash == 0 {
            job.config.paper_starting_cash = fallback_paper_starting_cash;
            changed = true;
        }
        // AU-W-COST: missing cost rates stay None (official schedule); the
        // old backfill wrote the workspace 0.0 as if the user had entered it.
        if job.config.execution_profile != workspace_execution_profile {
            let currency = if job.currency.trim().is_empty() {
                super::resolve_job_money(&job.config.stocks)
                    .map(|money| money.currency)
                    .unwrap_or("")
            } else {
                job.currency.as_str()
            };
            if let Err(message) = super::ownership::validate_execution_scope_change(
                job,
                &job.config.execution_provider,
                workspace_execution_profile,
                "",
                currency,
            ) {
                job.config.enabled = false;
                job.runtime.status = "blocked".to_string();
                job.runtime.last_error = Some(message.clone());
                job.runtime.recovery_note = Some(format!(
                    "이전 작업 실행 계좌 자동 변경 중단 · 보유 정리 또는 같은 계좌로 복구: {message}"
                ));
                changed = true;
            } else {
                job.config.execution_profile = workspace_execution_profile.to_string();
                changed = true;
            }
        }
    }
    changed
}

pub(super) fn new_job_id(name: &str) -> String {
    let mut slug = name
        .chars()
        .map(|ch| {
            if ch.is_ascii_alphanumeric() {
                ch.to_ascii_lowercase()
            } else {
                '-'
            }
        })
        .collect::<String>();
    while slug.contains("--") {
        slug = slug.replace("--", "-");
    }
    let slug = slug.trim_matches('-');
    let base = if slug.is_empty() { "job" } else { slug };
    format!("watch_{}_{}", base, Utc::now().timestamp_millis())
}

pub(super) fn lookup_stock_name(stocks: &[WatchBotStock], code: &str) -> String {
    stocks
        .iter()
        .find(|stock| stock.code.eq_ignore_ascii_case(code))
        .map(|stock| stock.name.clone())
        .unwrap_or_default()
}

pub(super) fn lookup_watch_stock<'a>(
    stocks: &'a [WatchBotStock],
    code: &str,
) -> Option<&'a WatchBotStock> {
    stocks
        .iter()
        .find(|stock| stock.code.eq_ignore_ascii_case(code))
}

pub(super) fn infer_stock_exchange_name(
    row: &WatchBotStockRuntime,
    config_stocks: &[WatchBotStock],
) -> String {
    if !row.exchange_name.trim().is_empty() {
        return row.exchange_name.clone();
    }
    config_stocks
        .iter()
        .find(|stock| stock.code.eq_ignore_ascii_case(&row.code))
        .map(|stock| stock.exchange_name.clone())
        .filter(|value| !value.trim().is_empty())
        .unwrap_or_default()
}

#[cfg(test)]
mod spl_s8_ui_tests {
    use super::*;
    use serde_json::json;

    #[test]
    fn s8ui_summary_effective_policy_values_and_sources() {
        let test_temp = crate::test_temp::TestTempDir::new("spl-s8ui");
        let root = test_temp.path().to_path_buf();
        let dir = root.join("shared/strategies");
        std::fs::create_dir_all(&dir).unwrap();
        std::fs::write(dir.join("s8ui.kis.yaml"), r#"
metadata: {name: s8ui}
strategy:
  id: s8ui
  position_sizing: {basis: equity_pct, value: 5}
risk:
  stop_loss: {enabled: true, percent: 2.0, basis: equity_pct}
watch_bot:
  time_window: {allow_entry_after_hhmm: '09:05', allow_entry_before_hhmm: '15:00', force_exit_at_hhmm: '15:15', allow_overnight: false}
"#).unwrap();
        let state = crate::state::EngineState { data_root: root.to_string_lossy().into_owned(), ..Default::default() };
        let config = |extra: serde_json::Value| -> WatchBotJobConfig {
            let mut value = json!({"id": "j", "name": "j", "strategy_id": "s8ui", "strategy_name": "s8ui"});
            value.as_object_mut().unwrap().extend(extra.as_object().unwrap().clone());
            serde_json::from_value(value).unwrap()
        };
        // Omitted = 전략 기본값 따름: YAML values with YAML sources.
        let view = effective_policy_view(&state, &config(json!({})));
        assert_eq!(view.error, None);
        assert!(!view.allow_overnight);
        assert_eq!(view.sources["allow_overnight"], "watch_bot");
        assert_eq!(view.force_exit_at_hhmm.as_deref(), Some("15:15"));
        assert_eq!(view.entry_allowed_after_hhmm.as_deref(), Some("09:05"));
        assert_eq!(view.entry_allowed_before_hhmm.as_deref(), Some("15:00"));
        assert_eq!((view.buy_sizing_basis.as_deref(), view.buy_sizing_value), (Some("equity_pct"), Some(5.0)));
        assert_eq!(view.sources["buy_sizing"], "position_sizing");
        assert_eq!((view.stop_loss_basis.as_deref(), view.stop_loss_pct), (Some("equity_pct"), Some(2.0)));
        // Explicit true / 0 % commit: request values with request source.
        let view = effective_policy_view(&state, &config(json!({
            "allow_overnight": true, "buy_sizing_basis": "available_cash_pct", "buy_sizing_value": 0.0
        })));
        assert!(view.allow_overnight);
        assert_eq!(view.sources["allow_overnight"], "request");
        assert_eq!((view.buy_sizing_basis.as_deref(), view.buy_sizing_value), (Some("available_cash_pct"), Some(0.0)));
        assert_eq!(view.sources["buy_sizing"], "request");
        // UI-F1 판별 사례: fixed_pair(수량 누락·basis+값 7) → 7주 확정.
        let view = effective_policy_view(&state, &config(json!({"buy_sizing_basis": "fixed_quantity", "buy_sizing_value": 7.0})));
        assert_eq!((view.buy_sizing_basis.as_deref(), view.buy_sizing_value, view.sources["buy_sizing"].as_str()), (Some("fixed_quantity"), Some(7.0), "request"));
        // same_basis_partial → 주문 경로와 같은 정책 오류(sizing_request_state).
        let view = effective_policy_view(&state, &config(json!({"buy_sizing_basis": "available_cash_pct"})));
        assert!(view.error.as_deref().is_some_and(|e| e.starts_with("RISK_POLICY_UNRESOLVED")), "{:?}", view.error);
        // FALSE_WITH_YAML_CLOCK: 요청 false + 작업 시각 누락 → YAML 15:15 상속.
        let view = effective_policy_view(&state, &config(json!({"allow_overnight": false})));
        assert_eq!(view.error, None);
        assert_eq!((view.allow_overnight, view.sources["allow_overnight"].as_str()), (false, "request"));
        assert_eq!((view.force_exit_at_hhmm.as_deref(), view.sources["force_exit_at_hhmm"].as_str()), (Some("15:15"), "watch_bot"));
        // Summary no longer fabricates job defaults for omitted fields.
        let job: WatchBotPersistedJob = serde_json::from_value(json!({"config": {"id": "j", "name": "j", "strategy_id": "s8ui", "strategy_name": "s8ui"}})).unwrap();
        let summary = job_summary(&job);
        assert_eq!((summary.quantity_per_trade, summary.allow_overnight), (None, None));
    }

    /// WTS #140 R1: 작업 사이징이 전략 YAML `position_sizing` 을 덮어쓰면 서버가 그 사실과 원본 값을 내려준다.
    #[test]
    fn wts140_sizing_override_flag_and_original_strategy_value() {
        let test_temp = crate::test_temp::TestTempDir::new("wts140-sizing");
        let root = test_temp.path().to_path_buf();
        let dir = root.join("shared/strategies");
        std::fs::create_dir_all(&dir).unwrap();
        std::fs::write(dir.join("with.kis.yaml"), "metadata: {name: with}\nstrategy:\n  id: with\n  position_sizing: {basis: equity_pct, value: 5}\n").unwrap();
        std::fs::write(dir.join("without.kis.yaml"), "metadata: {name: without}\nstrategy:\n  id: without\n").unwrap();
        let state = crate::state::EngineState { data_root: root.to_string_lossy().into_owned(), ..Default::default() };
        let config = |id: &str, extra: serde_json::Value| -> WatchBotJobConfig {
            let mut value = json!({"id": "j", "name": "j", "strategy_id": id, "strategy_name": id});
            value.as_object_mut().unwrap().extend(extra.as_object().unwrap().clone());
            serde_json::from_value(value).unwrap()
        };
        let committed = json!({"buy_sizing_basis": "fixed_quantity", "buy_sizing_value": 7.0});
        // ① YAML 있음 + 작업 미지정: 덮어쓰지 않음, 적용은 YAML.
        let view = effective_policy_view(&state, &config("with", json!({})));
        assert!(!view.sizing_overridden_by_job);
        assert_eq!(view.sources["buy_sizing"], "position_sizing");
        assert_eq!((view.strategy_buy_sizing_basis.as_deref(), view.strategy_buy_sizing_value), (Some("equity_pct"), Some(5.0)));
        // ② YAML 있음 + 작업 확정: 덮어씀, 원본 YAML 값 보존, 적용은 작업 값.
        let view = effective_policy_view(&state, &config("with", committed.clone()));
        assert!(view.sizing_overridden_by_job);
        assert_eq!(view.sources["buy_sizing"], "request");
        assert_eq!((view.buy_sizing_basis.as_deref(), view.buy_sizing_value), (Some("fixed_quantity"), Some(7.0)));
        assert_eq!((view.strategy_buy_sizing_basis.as_deref(), view.strategy_buy_sizing_value), (Some("equity_pct"), Some(5.0)));
        // ③ YAML 없음 + 작업 확정: 덮어쓸 대상 없음.
        let view = effective_policy_view(&state, &config("without", committed));
        assert!(!view.sizing_overridden_by_job);
        assert_eq!((view.strategy_buy_sizing_basis, view.strategy_buy_sizing_value), (None, None));
    }

    fn direct_doc(percent: Option<f64>, basis: Option<&str>) -> crate::parser::KisStrategy {
        let doc = json!({
            "metadata": {"name": "t127x130"},
            "strategy": {"id": "t127x130", "indicators": [],
                "entry": {"logic": "AND", "conditions": [{"indicator": "close", "operator": "greater_than", "value": 0}]}},
            "risk": {"stop_loss": {"enabled": true, "percent": 2.0, "basis": "equity_pct"}}
        });
        let mut strategy = crate::parser::parse_yaml_str(&serde_yaml::to_string(&doc).unwrap()).unwrap();
        let stop = strategy.risk.as_mut().unwrap().stop_loss.as_mut().unwrap();
        stop.percent = percent;
        stop.basis = basis.map(str::to_string);
        strategy
    }

    #[test]
    fn effective_stop_loss_policy_is_fail_closed_for_127_x_130() {
        assert_eq!(
            effective_stop_loss_policy(&direct_doc(None, Some("equity_pct"))),
            Err("RISK_FIELD_INVALID: risk.stop_loss.percent".to_string())
        );
        assert_eq!(
            effective_stop_loss_policy(&direct_doc(Some(f64::NAN), None)),
            Err("RISK_FIELD_INVALID: risk.stop_loss.percent".to_string())
        );
        assert_eq!(
            effective_stop_loss_policy(&direct_doc(Some(2.0), Some("equity_percent"))),
            Err("RISK_FIELD_INVALID: risk.stop_loss.basis".to_string())
        );
        for alias in ["equity_pct", "capital_pct", "account_pct"] {
            assert_eq!(
                effective_stop_loss_policy(&direct_doc(Some(2.0), Some(alias))),
                Ok((Some("equity_pct".to_string()), Some(2.0))),
                "{alias}"
            );
        }
        assert_eq!(
            effective_stop_loss_policy(&direct_doc(Some(2.0), None)),
            Ok((Some("entry_pct".to_string()), Some(2.0)))
        );
        let mut off = direct_doc(None, None);
        off.risk.as_mut().unwrap().stop_loss.as_mut().unwrap().enabled = false;
        assert_eq!(effective_stop_loss_policy(&off), Ok((None, None)));
    }
}
