//! Watch-bot evaluation orchestration.
//! N18 blocks domestic order candidates before OCO cleanup or intent creation.
//! Borrowing a supervisor grant or removing an existing stop for a blocked
//! replacement was rejected; standalone normal cancellation remains available.
//! N9-13 uses exclusive nested spans; symbol loops accumulate into fixed stage
//! totals. Overlapping stopwatches were rejected because their sum overcounts.
//!
//! SPLIT-P3B: all historical inputs use core history_cache health. Realtime
//! feed validation and quote-only protection remain independent of cache failure.
//! Received market rows are evaluated without writer-receipt admission. The
//! graph interpreter retains ordinary visibility and timestamp alignment.

use std::collections::{BTreeMap, HashMap, HashSet};

use super::cycle_metrics::{enter, Stage};
use super::helpers::{should_skip_duplicate_signal, signal_dedup_key};
use super::*;
use crate::graph_runtime::{
    interpreter::{
        evaluate_graph_plan_for_event_with_session_context_explained,
        evaluate_graph_plan_with_session_context_explained,
    },
    state::{apply_graph_state_updates, seed_graph_state_defaults},
};
use crate::strategy::Action;

#[cfg(test)]
tokio::task_local! {
    pub(super) static TEST_STOP_EGRESS_SAVED: Box<dyn Fn() + Send>;
}

pub(super) fn candidate_entry_halt_block_reason(
    snapshot: &Result<Option<GatewayEntryHaltSnapshot>, String>,
    config: &WatchBotJobConfig,
    side: &Side,
    code: &str,
    listing: Option<&str>,
    now: chrono::DateTime<Utc>,
) -> Option<&'static str> {
    if !matches!(side, Side::Buy) {
        return None;
    }
    match snapshot {
        Ok(Some(snapshot)) => snapshot.buy_block_reason(config, code.trim_start_matches('A'), listing.unwrap_or_default(), now),
        Ok(None) => None,
        Err(_) => super::execution_quality::entry_halt_block_reason(false, true, false, false),
    }
}

pub(super) struct EntryHaltCycle<'a> {
    client: &'a reqwest::Client,
    gateway: &'a str,
    user_id: &'a str,
    snapshots: HashMap<String, Result<Option<GatewayEntryHaltSnapshot>, String>>,
}

impl<'a> EntryHaltCycle<'a> {
    pub(super) fn new(client: &'a reqwest::Client, gateway: &'a str, user_id: &'a str) -> Self {
        Self { client, gateway, user_id, snapshots: HashMap::new() }
    }

    pub(super) async fn read(
        &mut self,
        config: &WatchBotJobConfig,
        money: WatchBotMoney,
        decision: &OrderDecision,
        code: &str,
    ) -> Option<&Result<Option<GatewayEntryHaltSnapshot>, String>> {
        if !config.vi_guard.block_buy_on_vi
            || config.dry_run
            || money.is_us()
            || !matches!(decision, OrderDecision::Ready { side: Side::Buy, .. })
        {
            return None;
        }
        let code = code.trim_start_matches('A');
        Some(match self.snapshots.entry(code.to_owned()) {
            std::collections::hash_map::Entry::Occupied(entry) => entry.into_mut(),
            std::collections::hash_map::Entry::Vacant(entry) => entry.insert(
                fetch_gateway_entry_halts(self.client, self.gateway, self.user_id, config, code).await,
            ),
        })
    }
}

pub(super) fn has_job_wide_unresolved_order(job: &WatchBotPersistedJob) -> bool {
    job.fills.iter().any(|fill| {
        has_unresolved_live_order_intent(std::slice::from_ref(fill))
            && !job.stocks.iter().any(|row| {
                fill.stock_code.eq_ignore_ascii_case(&row.code)
                    && row.broker_stop_protection.as_ref().is_some_and(|stop| {
                        stop.awaits_exit_settlement()
                            && stop.exit_attempt_id.is_some()
                            && stop.exit_attempt_id == fill.client_intent_id
                            && Some(&stop.cancel_operation_id) == fill.cancel_operation_id.as_ref()
                    })
            })
    })
}

// Keep the cycle's initialization decision together: legacy ownership replay
// and later mark-to-market updates must not stand in for this cash boundary.
fn seed_evaluation_performance(
    job: &mut WatchBotPersistedJob,
    paper_starting_cash: u64,
    balance_summary: Option<&GatewayBalanceSummary>,
    account_has_holdings: bool,
) {
    if job.config.dry_run {
        if job.performance.initial_capital == 0 {
            seed_job_performance(paper_starting_cash, &mut job.performance, 0);
        }
    } else if let Some(equity) = balance_summary
        .and_then(|summary| actual_account_total_equity(summary, account_has_holdings)) {
        seed_job_performance(paper_starting_cash, &mut job.performance, equity);
    }
}

/// Shared production/harness protection pass. The harness substitutes only
/// the history response; this call still performs the real cursor advancement.
#[allow(clippy::too_many_arguments)]
pub(super) async fn advance_protection(
    state: &EngineState, job: &WatchBotPersistedJob, row: &mut WatchBotStockRuntime,
    config: &crate::graph_runtime::protection::ProtectConfig, money: WatchBotMoney,
    session: &str, through: chrono::DateTime<Utc>, protection_only: bool, fill_deferred: bool,
) -> Option<bool> {
    if protection_only || fill_deferred { return None; }
    super::protect_ledger::advance(state, &job.config, row, config, money, session, through).await.0
}

#[allow(clippy::too_many_arguments)]
pub(super) fn protection_order_decision(
    row: &WatchBotStockRuntime, fills: &[WatchBotFill], base: OrderDecision,
    reason: &str, config: &crate::graph_runtime::protection::ProtectConfig,
    bull: Option<bool>, holding: u64, fresh: bool, force_exit_due: bool,
    protective_reason: Option<&str>, long_horizon_exit: Option<String>,
) -> OrderDecision {
    let base = super::protect_ledger::sell_decision(base, reason, config, bull, holding);
    if (force_exit_due || protective_reason.is_some()) && holding > 0 && fresh {
        let (signal_label, note) = if let Some(reason) = protective_reason {
            ("PROTECTIVE_SELL", format!("{reason}로 보유 수량을 정리합니다."))
        } else {
            ("FORCE_SELL", "강제 청산 시각 도달로 보유 수량을 우선 정리합니다.".to_string())
        };
        OrderDecision::Ready { side: Side::Sell, quantity: holding, signal_label, note: Some(note) }
    } else if row.protect.latched {
        super::protect_ledger::latch_decision(row, fills, fresh)
    } else if let Some(reason) = long_horizon_exit.filter(|_| holding > 0) {
        OrderDecision::Ready { side: Side::Sell, quantity: holding, signal_label: "LONG_HORIZON_SELL", note: Some(reason) }
    } else { base }
}

pub(super) fn protection_order_gate(
    decision: OrderDecision, job: &WatchBotPersistedJob, row: &WatchBotStockRuntime,
    limit: Option<u64>, date: &str,
) -> OrderDecision {
    match decision {
        OrderDecision::Ready { signal_label, .. } if !job.config.dry_run && super::protect_ledger::mismatch(job, &row.code).is_some() => OrderDecision::Blocked {
            signal_label, message: super::protect_ledger::mismatch(job, &row.code).unwrap_or_default(),
        },
        OrderDecision::Ready { side: Side::Buy, signal_label, .. } if super::protect_ledger::buy_block(row, job.runtime.buy_halt.as_ref(), limit, date).is_some() => OrderDecision::Blocked {
            signal_label, message: super::protect_ledger::buy_block(row, job.runtime.buy_halt.as_ref(), limit, date).unwrap_or_default(),
        },
        other => other,
    }
}

#[cfg(test)]
pub(super) fn protected_live_intent(
    row: &mut WatchBotStockRuntime,
    cancellation: Option<super::protect_ledger::StopCancelResult>,
    create: impl FnOnce(&WatchBotStockRuntime) -> super::ledger::StrategyFillOutcome,
) -> Option<super::ledger::StrategyFillOutcome> {
    if let Some(cancellation) = cancellation {
        if !super::protect_ledger::accept_stop_cancel(row, cancellation) { return None; }
    }
    Some(create(row))
}

fn apply_sell_quantity_ceiling(
    decision: OrderDecision,
    dry_run: bool,
    decision_holding_qty: u64,
    broker_holding: Option<&GatewayHolding>,
) -> OrderDecision {
    match decision {
        OrderDecision::Ready {
            side: Side::Sell,
            quantity,
            signal_label,
            note,
        } => {
            let owned_ceiling = quantity.min(decision_holding_qty);
            // A dry-run has no broker account by design. Its virtual job ledger
            // is the complete ownership boundary, so treating the intentionally
            // absent holdings response as a zero broker ceiling blocks every
            // simulated exit. Live still requires an exact broker row and keeps
            // min(job-owned, broker-available) as a reduction-only ceiling.
            let capped = if dry_run {
                owned_ceiling
            } else {
                let Some(holding) = broker_holding else {
                    return OrderDecision::Blocked {
                        signal_label,
                        message: "브로커 계좌에서 해당 종목 보유 정보를 확인하지 못해 SELL을 차단했습니다."
                            .to_string(),
                    };
                };
                ownership::sell_quantity_ceiling(
                    owned_ceiling,
                    holding.available_quantity.unwrap_or(holding.quantity),
                )
            };
            if capped == 0 {
                OrderDecision::Blocked {
                    signal_label,
                    message: if dry_run {
                        "작업 보유 수량이 0이어서 모의 매도를 막았습니다.".to_string()
                    } else {
                        "작업 보유 수량 또는 증권사 매도 가능 수량이 0이어서 매도를 막았습니다."
                            .to_string()
                    },
                }
            } else {
                let cap_note = (capped < quantity).then(|| {
                    if dry_run {
                        format!("작업 소유 상한으로 {}주에서 {}주로 축소", quantity, capped)
                    } else {
                        format!(
                            "작업 소유/브로커 매도가능 상한으로 {}주에서 {}주로 축소",
                            quantity, capped
                        )
                    }
                });
                OrderDecision::Ready {
                    side: Side::Sell,
                    quantity: capped,
                    signal_label,
                    note: match (note, cap_note) {
                        (Some(existing), Some(extra)) => Some(format!("{existing} / {extra}")),
                        (Some(existing), None) => Some(existing),
                        (None, Some(extra)) => Some(extra),
                        (None, None) => None,
                    },
                }
            }
        }
        other => other,
    }
}

impl WatchBotManager {
    pub(super) async fn evaluate_job_once(
        &self,
        state: Arc<EngineState>,
        user_id: &str,
        mode: &str,
        workspace_kind: &str,
        job_id: &str,
    ) -> Result<(), String> {
        self.refresh_workspace_ownership_diagnostics(&state, user_id, mode, workspace_kind)
            .await?;
        self.evaluate_job_once_internal(state, user_id, mode, workspace_kind, job_id, None)
            .await
    }

    pub(super) async fn evaluate_job_event_once(
        &self,
        state: Arc<EngineState>,
        user_id: &str,
        mode: &str,
        workspace_kind: &str,
        job_id: &str,
        runtime_event: &WatchBotRuntimeEventRecord,
    ) -> Result<(), String> {
        self.evaluate_job_once_internal(
            state,
            user_id,
            mode,
            workspace_kind,
            job_id,
            Some(runtime_event),
        )
        .await
    }

    async fn evaluate_job_once_internal(
        &self,
        state: Arc<EngineState>,
        user_id: &str,
        mode: &str,
        workspace_kind: &str,
        job_id: &str,
        runtime_event: Option<&WatchBotRuntimeEventRecord>,
    ) -> Result<(), String> {
        self.measure_attempt(
            runtime_key(user_id, mode, workspace_kind, job_id),
            runtime_event
                .map(|event| super::cycle_metrics::Trigger::event(&event.event.kind))
                .unwrap_or(super::cycle_metrics::Trigger::Manual),
            Box::pin(self.evaluate_job_once_measured(
                state,
                user_id,
                mode,
                workspace_kind,
                job_id,
                runtime_event,
            )),
        )
        .await
    }

    async fn evaluate_job_once_measured(
        &self,
        state: Arc<EngineState>,
        user_id: &str,
        mode: &str,
        workspace_kind: &str,
        job_id: &str,
        runtime_event: Option<&WatchBotRuntimeEventRecord>,
    ) -> Result<(), String> {
        let _workspace_stage = enter(Stage::WorkspaceUniverse);
        let workspace = self.workspace_snapshot(user_id, mode, workspace_kind).await;
        let kill_switch = workspace.kill_switch;
        let mut snapshot = workspace
            .jobs
            .into_iter()
            .find(|job| job.config.id == job_id)
            .ok_or_else(|| "작업을 찾을 수 없습니다".to_string())?;
        super::cycle_metrics::context(&snapshot.config);
        let mut expected_revision = snapshot.runtime.state_revision;
        let authored_money = resolve_job_money(&snapshot.config.stocks)?;
        super::ownership::ensure_job_ownership(&mut snapshot, &state.data_root, authored_money);
        let mut orphan_recovered_codes = HashSet::<String>::new();

        // A durable position/pending intent stays in every runtime membership
        // surface. Keep the authored list separately so this effective-only
        // reinjection never silently rewrites the operator's configuration.
        {
            let effective = super::ownership::effective_stocks_with_protected(&snapshot);
            let authored_codes = snapshot
                .config
                .stocks
                .iter()
                .map(|stock| stock.code.trim().to_ascii_uppercase())
                .collect::<HashSet<_>>();
            for (code, position) in &mut snapshot.ownership.positions {
                if position.diagnostic.kind == "ownership_orphan_recovered"
                    && authored_codes.contains(&code.trim().to_ascii_uppercase())
                {
                    position.diagnostic.kind.clear();
                    position.diagnostic.severity.clear();
                    position.diagnostic.message.clear();
                    position.diagnostic.revision = position.diagnostic.revision.saturating_add(1);
                    position.diagnostic.updated_at = Some(now_rfc3339());
                }
            }
            if effective.len() != snapshot.config.stocks.len() {
                orphan_recovered_codes.extend(
                    effective
                        .iter()
                        .map(|stock| stock.code.trim().to_ascii_uppercase())
                        .filter(|code| !authored_codes.contains(code)),
                );
                snapshot.authored_stocks = Some(snapshot.config.stocks.clone());
                let recovered = effective.len().saturating_sub(snapshot.config.stocks.len());
                snapshot.config.stocks = effective;
                let mut transitioned = false;
                for code in &orphan_recovered_codes {
                    if let Some(position) = snapshot.ownership.positions.get_mut(code) {
                        if position.diagnostic.kind != "ownership_orphan_recovered" {
                            position.diagnostic.revision =
                                position.diagnostic.revision.saturating_add(1);
                            position.diagnostic.updated_at = Some(now_rfc3339());
                            transitioned = true;
                        }
                        position.diagnostic.kind = "ownership_orphan_recovered".to_string();
                        position.diagnostic.severity = "warning".to_string();
                        position.diagnostic.message = "명시 감시 목록 밖의 작업 소유 포지션을 유효 평가·구독 대상에 복구했습니다. 기존 SELL 보호만 유지하고 신규 BUY에는 쓰지 않습니다.".to_string();
                    }
                }
                if transitioned {
                    push_event(
                        &mut snapshot.events,
                        new_event(
                            "ownership_orphan_recovered",
                            "warning",
                            None,
                            None,
                            format!(
                                "명시 종목 목록 밖의 소유/미결 종목 {recovered}개를 이번 실행의 유효 대상에 복구했습니다."
                            ),
                            snapshot.config.dry_run,
                            None,
                        ),
                    );
                }
            }
        }

        let money = resolve_job_money(&snapshot.config.stocks)?;
        let session_definition = super::market::validate_config_market_session(&snapshot.config)?;
        if let Some(record) = runtime_event {
            super::event_runtime::validate_runtime_event(&record.event)?;
            if snapshot.config.dry_run {
                return Err("모의 실행 작업은 실시간 사건을 평가하지 않습니다".to_string());
            }
            if matches!(record.event.kind.as_str(), "order_fill" | "position_closed") {
                if !record
                    .event
                    .provider
                    .eq_ignore_ascii_case(&snapshot.config.execution_provider)
                {
                    return Err("체결 사건의 증권사가 작업의 증권사와 다릅니다".to_string());
                }
                if !record.event.profile.trim().is_empty()
                    && !record
                        .event
                        .profile
                        .eq_ignore_ascii_case(&snapshot.config.execution_profile)
                {
                    return Err("체결 사건의 계좌 구분이 작업과 다릅니다".to_string());
                }
            }
            let expected_market = if money.is_us() { "us" } else { "kr" };
            if record.event.market != expected_market {
                return Err("사건의 시장이 작업 시장과 다릅니다".to_string());
            }
            if record.event.kind == "quote_tick" || super::event_runtime::is_continuity_wakeup(&record.event) {
                let selected = snapshot
                    .config
                    .market_session
                    .as_deref()
                    .ok_or_else(|| "시세 사건을 받으려면 거래 시간을 지정해야 합니다".to_string())?;
                if record.event.session.as_deref() != Some(selected) {
                    return Err("시세 사건의 거래 시간이 작업 설정과 다릅니다".to_string());
                }
            }
            if !snapshot
                .config
                .stocks
                .iter()
                .any(|stock| stock.code.eq_ignore_ascii_case(&record.event.symbol))
            {
                return Err(format!(
                    "사건 종목 {}이 작업 대상 종목에 없습니다",
                    record.event.symbol
                ));
            }
        }
        if !super::persisted_money_matches(&snapshot.currency, snapshot.money_scale, money) {
            if !snapshot.fills.is_empty() {
                return Err(
                    "체결 기록 통화와 종목 시장 불일치 · 시장별 새 작업 필요"
                        .to_string(),
                );
            }
            // Legacy US jobs were fail-closed before any fill but may have a
            // KRW-seeded empty performance snapshot. Re-seed in the correct
            // ledger domain instead of multiplying an ambiguous old snapshot.
            snapshot.currency = money.currency.to_string();
            snapshot.money_scale = money.scale;
            snapshot.account = WatchBotAccountSnapshot::default();
            snapshot.performance = WatchBotPerformanceSummary::default();
            snapshot.equity_curve.clear();
            snapshot.symbol_curves.clear();
        } else {
            // Metadata-only migration for legacy domestic jobs. Their scale-1
            // fill ledger already has KRW meaning and must not be re-seeded.
            snapshot.currency = money.currency.to_string();
            snapshot.money_scale = money.scale;
        }

        let execution_provider = snapshot.config.execution_provider.clone();
        let execution_profile = snapshot.config.execution_profile.clone();
        let execution_capabilities = super::execution_policy::execution_capabilities(&execution_provider, money);
        // 모의 프로필은 제거됐다 — 어떤 프로필이 와도 실전 모드다.
        let execution_account =
            super::fill_runtime::live_execution_account_scope(&state, &execution_provider);
        // Scope diagnostics are persisted only by the workspace reducer. This
        // evaluation clone reads the same predicate solely to fail closed.
        let scope_block_reason = super::ownership::execution_scope_block_reason(
            &snapshot,
            money.currency,
            &execution_provider,
            &execution_profile,
            &execution_account,
        );
        if let Some(record) = runtime_event
            .filter(|record| matches!(record.event.kind.as_str(), "order_fill" | "position_closed"))
        {
            if !record.event.account.trim().is_empty()
                && !execution_account.trim().is_empty()
                && normalize_account_scope(&record.event.account)
                    != normalize_account_scope(&execution_account)
            {
                return Err(format!(
                    "사건 계좌({})와 작업 계좌({execution_account}) 불일치",
                    record.event.account
                ));
            }
        }
        // N18: blocked candidates do not acquire order credentials. Existing
        // timeout/orphan cancellations acquire credentials on their own paths.
        // B2 브래킷(opt-in, 기본 OFF): 브로커 잔류 스톱은 KIS 실주문에서만. 함수 스코프로
        // 미리 캡처해 per-stock 루프 안에서 config를 재차용하지 않는다(차용 충돌 회피).
        let broker_stop_use = snapshot.config.use_broker_stop;
        let broker_stop_price = snapshot
            .config
            .protective_stop_price
            .filter(|v| v.is_finite() && *v > 0.0);
        let execution_market = if money.is_us() { "us" } else { "kr" };
        let broker_stop_spec = core_engine_rust::broker_stop_contract::spec(&execution_provider, execution_market);
        let broker_stop_eligible = broker_stop_use && !snapshot.config.dry_run
            && core_engine_rust::broker_stop_contract::is_supported(&execution_provider, execution_market);
        // 파라미터 오류 + 보유 포지션: 신규 진입은 막고 보호 청산 패스만 이어 간다.
        let mut param_error_protection_only: Option<String> = None;
        let strategy_runtime = match resolve_job_runtime(&state, &snapshot.config) {
            Ok(runtime) => runtime,
            Err(err) if super::fingerprint::is_strategy_param_validation_error(&err)
                && super::fingerprint::job_has_open_exposure(&snapshot) =>
            {
                let runtime = super::decision::protection_only_runtime(&state, &snapshot.config)
                    .map_err(|protect_err| super::fingerprint::format_protection_fallback_error(&err, &protect_err))?;
                param_error_protection_only = Some(err);
                runtime
            }
            Err(err) => return Err(err),
        };
        let broker_stop_risk = match &strategy_runtime {
            ResolvedJobRuntime::Graph(plan) => Some(&plan.risk),
            _ => None,
        };
        let wake_on_repair = super::quote_runtime::uses_minute_wakeups(&snapshot.config, &strategy_runtime);
        if !wake_on_repair && runtime_event.is_some_and(|record| super::event_runtime::is_continuity_wakeup(&record.event)) {
            return Err("분 경계 사건을 평가할 실전 분봉 마감 전략이 아닙니다".into());
        }
        let (protect_config, daily_buy_limit) = super::protect_ledger::settings(&strategy_runtime);
        if runtime_event.is_some() && !matches!(&strategy_runtime, ResolvedJobRuntime::Graph(_)) {
            return Err(
                "실시간 사건 실행은 그래프 전략만 지원"
                    .to_string(),
            );
        }
        if snapshot.config.dry_run {
            if let ResolvedJobRuntime::Graph(plan) = &strategy_runtime {
                let live_only = crate::graph_runtime::model::live_only_entry_triggers(plan);
                if !live_only.is_empty() {
                    return Err(
                        crate::graph_runtime::model::LIVE_ONLY_SIMULATION_BLOCK_REASON.to_string(),
                    );
                }
            }
        }
        let has_fill_entrypoint = protect_config.enabled() || matches!(&strategy_runtime, ResolvedJobRuntime::Graph(plan)
        if plan.entrypoints.iter().any(|entrypoint| {
            matches!(entrypoint.trigger.as_str(), "order_fill" | "position_closed")
        }));
        let has_session_boundary_entrypoint = matches!(&strategy_runtime, ResolvedJobRuntime::Graph(plan)
        if plan.entrypoints.iter().any(|entrypoint| {
            matches!(entrypoint.trigger.as_str(), "session_open" | "session_close")
        }));
        // 테마 E §1.5 Layer1: only pay the per-symbol fundamentals fetch when this
        // job's graph actually screens on `fund.*` sources.
        let wants_fundamentals = snapshot
            .config
            .risk_policy
            .long_term_fundamental_metric
            .is_some()
            || match &strategy_runtime {
                ResolvedJobRuntime::Graph(plan) => graph_plan_uses_fundamentals(plan),
                ResolvedJobRuntime::Legacy { .. } => false,
            };
        let quote_tick = runtime_event
            .filter(|record| record.event.kind == "quote_tick")
            .map(|record| super::quote_runtime::quote_tick_from_event(&record.event))
            .transpose()?;
        drop(_workspace_stage);
        let _quotes_stage = enter(Stage::QuotesPrefilter);
        let batch_prices = fetch_gateway_batch_prices(
            &state.http,
            &state.gateway_internal_url,
            user_id,
            "prod",
            &snapshot.config.stocks,
        )
        .await
        .unwrap_or_default();
        let mut price_map: HashMap<String, GatewayBatchPrice> = batch_prices
            .into_iter()
            .map(|quote| (quote.stock_code.to_uppercase(), quote))
            .collect();
        if let Some(record) = runtime_event.filter(|record| record.event.kind == "quote_tick") {
            let quote = super::quote_runtime::quote_gateway_price(&record.event)?;
            price_map.insert(quote.stock_code.to_ascii_uppercase(), quote);
        }
        let mut entry_halts = EntryHaltCycle::new(&state.http, &state.gateway_internal_url, user_id);
        super::cycle_metrics::context(&snapshot.config);
        drop(_quotes_stage);
        let _account_stage = enter(Stage::AccountReconcile);
        let (history_start_date, history_end_date) =
            super::gateway::watch_bot_history_date_window(Some(&snapshot.config), money, Utc::now());
        let account = async {
            if snapshot.config.dry_run {
                Ok((
                    HashMap::<String, GatewayHolding>::new(),
                    Some(GatewayBalanceSummary::default()),
                    HashMap::<String, u64>::new(),
                    Vec::<GatewayOrderHistoryOrder>::new(),
                ))
            } else {
                let market_ctx = super::gateway::GatewayMarketContext {
                    client: &state.http,
                    gateway_base: &state.gateway_internal_url,
                    user_id,
                    mode: &execution_profile,
                    execution_provider: &execution_provider,
                    execution_profile: &execution_profile,
                    money,
                    stocks: &snapshot.config.stocks,
                };
                let (holdings, balance_summary, pending, order_history) =
                    super::gateway::fetch_gateway_market_account(
                        &market_ctx, &price_map, &history_start_date, &history_end_date,
                    )
                    .await?;
                let holdings_map: HashMap<String, GatewayHolding> = holdings
                    .into_iter()
                    .map(|holding| (holding.stock_code.to_uppercase(), holding))
                    .collect();
                let pending_map: HashMap<String, u64> =
                    pending.into_iter().fold(HashMap::new(), |mut acc, order| {
                        let key = order.stock_code.to_uppercase();
                        let entry = acc.entry(key).or_insert(0);
                        *entry += order.unfilled_qty;
                        acc
                    });
                Ok((holdings_map, balance_summary, pending_map, order_history))
            }
        }.await;
        let (holdings_map, balance_summary, _pending_map, order_history) = match account {
            Ok(account) => account,
            Err(error) => {
                let mut updated = snapshot.clone();
                let mut changed = false;
                for mut row in snapshot.stocks.clone() {
                    if super::model::broker_stop::mark_remaining_unverified(&mut updated, &mut row) {
                        super::protect_ledger::copy_runtime_projection(&mut updated, &row);
                        changed = true;
                    }
                }
                if changed {
                    self.persist_job_update(&state.data_root, user_id, mode, workspace_kind,
                        expected_revision, &execution_account, updated).await?;
                }
                return Err(error);
            }
        };

        if balance_summary.is_none() {
            mark_account_unconfirmed(&mut snapshot);
        }
        let account_has_holdings = holdings_map.values().any(|holding| holding.quantity > 0);

        // A0 only proposes facts. The manager owner lock rechecks the complete
        // job revision and fsyncs accepted anchors before this cycle can consume
        // them. An index input stays explicitly unavailable until its separate
        // anchor policy is selected.
        let mut observation_facts = if snapshot.runtime.observation_context.is_some() {
            super::observation_inputs::acquire(&state, &snapshot, user_id, mode).await
        } else {
            HashMap::new()
        };
        if !observation_facts.is_empty() {
            if let Some((revision, published)) = self
                .accept_observation_facts(
                    super::cycle::ObservationScope {
                        data_root: &state.data_root,
                        user_id,
                        mode,
                        workspace_kind,
                        job_id,
                    },
                    expected_revision,
                    &mut observation_facts,
                )
                .await?
            {
                expected_revision = revision;
                snapshot.runtime.state_revision = revision;
                snapshot.runtime.observation_context = published.runtime.observation_context;
                snapshot.runtime.observation_anchors = published.runtime.observation_anchors;
                snapshot.runtime.observation_sources = published.runtime.observation_sources;
            }
        }

        let mut updated = snapshot.clone();
        updated.runtime.max_daily_buys_per_symbol = daily_buy_limit;
        updated.runtime.total_cycles += 1;
        updated.runtime.last_run_at = Some(now_rfc3339());
        updated.runtime.last_error = param_error_protection_only.clone();
        if param_error_protection_only.is_some() && updated.runtime.buy_halt.is_none() {
            updated.runtime.buy_halt = Some(super::model::WatchBotBuyHalt {
                reason: "STRATEGY_PARAM_INVALID_PROTECTION_ONLY".into(),
                since: now_rfc3339(),
            });
        }
        updated.runtime.status = if kill_switch {
            "paused".to_string()
        } else {
            "running".to_string()
        };
        updated.runtime.recovery_note = None;
        set_runtime_checkpoint(
            &mut updated.runtime,
            if kill_switch {
                "cycle_kill_switch"
            } else {
                "cycle_evaluating"
            },
            if kill_switch {
                "킬 스위치가 켜져 있어 시그널만 평가합니다."
            } else {
                "시그널 평가와 주문 판단을 진행 중입니다."
            },
        );

        let mut execution_settings = resolved_job_execution_settings(&updated.config);
        // AU-W-COST-F1: read once per cycle; a failed read leaves costs unknown
        // (new buys held, sells continue).
        if let (true, Some(market), false) = (
            execution_settings.costs.needs_schedule(),
            execution_settings.costs.market(),
            execution_settings.costs.broker().is_empty(),
        ) {
            let mut symbols = updated
                .config
                .stocks
                .iter()
                .map(|stock| stock.code.trim().to_ascii_uppercase())
                .chain(updated.fills.iter().map(|fill| fill.stock_code.trim().to_ascii_uppercase()))
                .filter(|code| !code.is_empty())
                .collect::<Vec<_>>();
            symbols.sort();
            symbols.dedup();
            if !symbols.is_empty() {
                match super::gateway::fetch_gateway_order_schedule(
                    &state.http,
                    &state.gateway_internal_url,
                    user_id,
                    mode,
                    execution_settings.costs.broker(),
                    market,
                    &symbols,
                    &super::cost_schedule::fund_tax_basis_dates(&updated.fills),
                    &super::cost_schedule::fill_trade_dates(&updated.fills, market == "us"),
                )
                .await
                {
                    Ok(schedule) => {
                        if schedule.data.basis != "latest" {
                            tracing::info!(job = %updated.config.id, basis = %schedule.data.basis, "watch-bot cost schedule basis");
                        }
                        execution_settings.costs = execution_settings.costs.with_schedule(schedule)
                    }
                    Err(reason) => tracing::warn!(job = %updated.config.id, %reason, "watch-bot cost schedule unavailable"),
                }
            }
        }
        execution_settings.paper_starting_cash = money
            .config_amount_to_ledger(execution_settings.paper_starting_cash)
            .max(1);
        seed_evaluation_performance(
            &mut updated, execution_settings.paper_starting_cash,
            balance_summary.as_ref(), account_has_holdings,
        );
        use super::model::broker_stop::{self, Phase};
        let stop_cycle = broker_stop::Cycle {
            gateway: super::gateway::StopGateway {
                state: &state, user_id, mode, provider: &execution_provider, profile: &execution_profile,
                account: &execution_account, job_id, market: execution_market,
            },
            workspace_kind, money, costs: &execution_settings.costs,
        };
        let mut stop_blocked = HashSet::new();
        if !updated.config.dry_run {
            for mut row in updated.stocks.clone() {
                let allow_restore = !kill_switch && snapshot.runtime.status != "halted" && scope_block_reason.is_none();
                // Fresh live price in ledger units; unknown when absent or stale.
                let ratchet_live_price = price_map
                    .get(&row.code.to_uppercase())
                    .filter(|q| q.price.is_finite() && q.price > 0.0
                        && super::gateway::gateway_price_is_fresh_at(q.recv_ts, super::order_candle_guard::now().timestamp_millis()))
                    .map(|q| money.to_ledger(q.price));
                let result = async {
                    stop_cycle.reconcile_resting(self, &mut updated, &mut expected_revision, &mut row).await?;
                    stop_cycle.recover_priced(self, &mut updated, &mut expected_revision, &mut row, allow_restore, ratchet_live_price).await?;
                    stop_cycle.resolve_unresolved_submission(self, &mut updated, &mut expected_revision, &mut row).await?;
                    if broker_stop_eligible && updated.config.broker_stop_trailing_ratchet {
                        let derived = super::model::broker_stop_w3::derive_broker_stop_trigger_with_source(
                            broker_stop_price, broker_stop_risk, &row, None, None,
                        );
                        let desired_source = derived.map(|(_, _, source)| source);
                        let desired = derived.and_then(|(raw, explicit, _)| {
                            super::model::broker_stop_w3::broker_stop_ledger_prices(
                                raw, explicit, updated.config.broker_stop_slippage_pct, money,
                            )
                        });
                        let now_utc = super::order_candle_guard::now();
                        let live_price = ratchet_live_price;
                        let venue_confirmed = !money.is_us()
                            || lookup_watch_stock(&updated.config.stocks, &row.code).ok_or(()).and_then(|s| us_stop_venue(s).map_err(|_| ())).is_ok();
                        let inputs = super::model::broker_stop_w3::RatchetInputs {
                            provider: &execution_provider,
                            market: execution_market,
                            kill_switch,
                            halted: snapshot.runtime.status == "halted",
                            scope_blocked: scope_block_reason.is_some(),
                            session_open: crate::n18_order_guard::policy()
                                .check(now_utc, !money.is_us(), crate::n18_order_guard::Operation::New)
                                .is_ok(),
                            venue_confirmed,
                            protection_phase: None,
                            unresolved_live_intent: false,
                            latched: false,
                            resting_order_present: false,
                            current_trigger: None,
                            desired,
                            live_price,
                        };
                        stop_cycle.ratchet_with_source(self, &mut updated, &mut expected_revision, &mut row, inputs, desired_source).await?;
                    }
                    Ok(())
                }.await;
                if let Err(error) = result {
                    broker_stop::record_symbol_failure(&mut row, error)?;
                    stop_blocked.insert(row.code.to_uppercase());
                    super::protect_ledger::copy_runtime_projection(&mut updated, &row);
                }
            }
            if !stop_blocked.is_empty() {
                super::ownership::sync_job_runtime(&mut updated, &state.data_root);
            }
        }
        let mut close_transition = None::<(WatchBotRuntimeEventEnvelope, u64)>;
        if !updated.config.dry_run {
            // WTS #16: shared gateway reconciliation. Pull, re-decide with the
            // Rust contract, apply the ledger effect once, then ACK. A transport
            // failure leaves the gateway-side lock/unresolved state untouched.
            let client = super::gateway_reconcile::ReconcileClient {
                http: &state.http, base: &state.gateway_internal_url, user_id, mode,
                provider: &execution_provider, profile: &execution_profile,
            };
            let contract = crate::calendar_contract::contract_dir().join("order-reconcile-v1.json");
            match std::fs::read(contract).map_err(|_| "주문 대사 계약을 읽을 수 없습니다".to_string())
                .and_then(|raw| serde_json::from_slice::<core_engine_rust::order_reconcile::Contract>(&raw)
                    .map_err(|_| "주문 대사 계약 형식 오류".to_string()))
            {
                Ok(contract) => match client.pull_persist_ack(
                    if money.is_us() { "us" } else { "kr" }, &mut updated, &contract,
                    &execution_settings.costs, money,
                    |snapshot| self.persist_job_update(
                        &state.data_root, user_id, mode, workspace_kind, expected_revision,
                        &execution_account, snapshot,
                    ),
                ).await {
                    Ok((errors, revision)) => {
                        if let Some(revision) = revision { expected_revision = revision; }
                        if !errors.is_empty() {
                            set_runtime_checkpoint(
                                &mut updated.runtime, "order_reconcile_rejected",
                                &format!("주문 대사 결과 적용 거부 · {}", errors.join(" / ")),
                            );
                        }
                    }
                    Err(reason) => tracing::warn!(job = %job_id, %reason, "gateway order reconcile unavailable"),
                },
                Err(reason) => tracing::warn!(job = %job_id, %reason, "order reconcile contract unavailable"),
            }
            reconcile_unbound_live_order_intents(
                &mut updated.fills,
                &mut updated.approval_candidates,
                &order_history,
                if money.is_us() { "us" } else { "kr" },
            );
        }
        // A deferred fill can roll back quantity changes, but keeps recovered
        // order identities and their consumed approvals together.
        let fills_before = updated.fills.clone();
        if !updated.config.dry_run {
            if has_job_wide_unresolved_order(&updated) {
                set_runtime_checkpoint(
                    &mut updated.runtime,
                    "order_intent_reconciliation_blocked",
                    "주문번호 미확인 주문 있음 · 재전송·체결 실행 차단",
                );
                self.persist_job_update(
                    &state.data_root,
                    user_id,
                    mode,
                    workspace_kind,
                    expected_revision,
                    &execution_account,
                    updated,
                )
                .await?;
                return Err(
                    "미결 주문 확인 실패 · 중복 주문 방지로 실행 차단"
                        .to_string(),
                );
            }
            let timeout_cancellations = super::execution_policy::timed_out_limit_orders(
                &updated.fills,
                &updated.config.execution_policy,
                Utc::now().timestamp(),
            );
            if !timeout_cancellations.is_empty() {
                if execution_capabilities.cancel == super::execution_policy::OrderAdapter::Unsupported {
                    set_runtime_checkpoint(
                        &mut updated.runtime,
                        "limit_timeout_capability_blocked",
                        "시간 초과 주문 취소를 지원하지 않습니다",
                    );
                    self.persist_job_update(
                        &state.data_root,
                        user_id,
                        mode,
                        workspace_kind,
                        expected_revision,
                        &execution_account,
                        updated,
                    )
                    .await?;
                    return Err(
                        "시간 초과 주문 취소를 지원하지 않습니다"
                            .to_string(),
                    );
                }
                // 접수·불명이 한 건도 없으면(전부 확정 거절) 원주문은 그대로이므로 평가를 멈추지
                // 않고 아래 대사·정상 평가로 계속한다(체결 갱신·다른 종목 보호 청산이 동결되면 안 됨).
                let mut cancel_in_flight = false;
                for cancellation in timeout_cancellations {
                    // 국내는 기존 게이트웨이 취소(KIS 는 원주문 구분 확인, 미확인이면 빈 값).
                    // 미장은 원주문 세션·거래소로만 취소하며 기록이 없으면 fail-closed 한다.
                    let confirmed = match execution_capabilities.cancel {
                        super::execution_policy::OrderAdapter::GatewayOverseas => {
                            super::gateway::cancel_gateway_overseas_order(
                                &state.data_root,
                                &state.http,
                                &state.gateway_internal_url,
                                user_id,
                                &execution_profile,
                                &execution_provider,
                                &cancellation.order_id,
                                &cancellation.stock_code,
                                &cancellation.side,
                                cancellation.remaining_quantity,
                                cancellation.order_session.as_deref(),
                                cancellation.venue.as_deref(),
                            )
                            .await
                            .map(|_| ())
                        }
                        _ => {
                            cancel_gateway_broker_stop(
                                &state.data_root,
                                &state.http,
                                &state.gateway_internal_url,
                                user_id,
                                &execution_profile,
                                &execution_provider,
                                &cancellation.order_id,
                                &cancellation.stock_code,
                                cancellation.remaining_quantity,
                                &cancellation.broker_org_no,
                                cancellation.broker_ord_dvsn.as_deref(),
                            )
                            .await
                        }
                    };
                    let disposition = super::execution_policy::complete_timeout_cancellation(
                        &mut updated.fills,
                        &cancellation,
                        confirmed,
                    )?;
                    use super::execution_policy::CancelDisposition;
                    cancel_in_flight |= disposition != CancelDisposition::Rejected;
                    push_event(
                        &mut updated.events,
                        new_event(
                            "execution",
                            "warning",
                            Some(&cancellation.stock_code),
                            None,
                            match disposition {
                                CancelDisposition::Accepted => format!(
                                    "지정가 주문 {}이 시간 초과되어 취소를 접수했습니다. 브로커 대사로 잔량을 확인한 뒤{}.",
                                    cancellation.order_id,
                                    if cancellation.replace_remaining { " 남은 수량을 다시 주문합니다" } else { " 마칩니다" }
                                ),
                                CancelDisposition::Rejected => format!(
                                    "지정가 주문 {} 취소가 거절되어 원주문을 그대로 유지합니다.",
                                    cancellation.order_id
                                ),
                                CancelDisposition::Unknown => format!(
                                    "지정가 주문 {} 취소 결과를 확인하지 못했습니다. 브로커 대사 전까지 새 주문을 보류합니다.",
                                    cancellation.order_id
                                ),
                            },
                            true,
                            None,
                        ),
                    );
                }
                if cancel_in_flight {
                    set_runtime_checkpoint(
                        &mut updated.runtime,
                        "limit_timeout_cancelled",
                        "시간 초과된 미체결 잔량 취소 요청을 저장했습니다. 브로커 대사로 잔량을 확정한 뒤 다음 주기에 모든 확인을 다시 거칩니다.",
                    );
                    self.persist_job_update(
                        &state.data_root,
                        user_id,
                        mode,
                        workspace_kind,
                        expected_revision,
                        &execution_account,
                        updated,
                    )
                    .await?;
                    return Ok(());
                }
            }
            if let Some(record) = runtime_event.filter(|record| record.event.kind == "order_fill") {
                let strategy_qty_before = super::ownership::owned_quantity_for_symbol(
                    &updated,
                    &record.event.symbol,
                    money,
                );
                let applied = apply_runtime_fill_event(
                    &mut updated.fills,
                    &record.event,
                    &execution_settings.costs,
                    money,
                )?;
                if !applied {
                    set_runtime_checkpoint(
                        &mut updated.runtime,
                        "fill_already_reflected",
                        "이미 반영된 체결 · 재평가 생략",
                    );
                    super::event_runtime::mark_runtime_event_processed(
                        &mut updated,
                        &record.dedupe_key,
                    )?;
                    self.persist_job_update(
                        &state.data_root,
                        user_id,
                        mode,
                        workspace_kind,
                        expected_revision,
                        &execution_account,
                        updated,
                    )
                    .await?;
                    return Ok(());
                }
                close_transition = Some((record.event.clone(), strategy_qty_before));
            } else if !has_fill_entrypoint {
                // Jobs without fill entrypoints retain the legacy aggregate REST
                // reconciliation. Fill-enabled jobs must let the source emit an
                // incremental event instead of silently consuming the delta here.
                reconcile_live_fill_records(
                    &mut updated.fills,
                    &order_history,
                    &execution_settings.costs,
                );
            }
        }
        let protection_session = updated.config.market_session.clone().unwrap_or_default();
        let reconcile_at = runtime_event.and_then(|record| chrono::DateTime::parse_from_rfc3339(&record.event.event_at).ok())
            .map(|at| at.with_timezone(&Utc)).unwrap_or_else(Utc::now);
        let today = super::portfolio_risk::market_date_key(Utc::now().timestamp(), money);
        for fill in &mut updated.fills {
            super::protect_ledger::reserve(fill, money);
            super::protect_ledger::confirm(fill);
            if let Some(history) = super::reconcile::matching_order_history(fill, &order_history) {
                if has_fill_entrypoint && history.filled_qty <= fill.quantity {
                    reconcile_live_fill_records(std::slice::from_mut(fill), std::slice::from_ref(history), &execution_settings.costs);
                }
                super::protect_ledger::release_from_history(fill, history, &today, money.is_us());
            }
        }
        let protection_fill_deferred = !updated.config.dry_run && super::protect_ledger::apply_fill_changes(&state, &mut updated, &fills_before, &protect_config, money, &protection_session, reconcile_at).await.is_err();
        if protection_fill_deferred {
            // Keep the durable event accepted and retain the pre-fill accounting.
            // Completed prefix bars/gap survive; the event is retried after history recovers.
            updated.fills = fills_before.clone();
            close_transition = None;
        } else {
            // 롤백되지 않은 대사 결과로만 재주문 계획을 연다(계획만 남는 불일치 방지).
            super::execution_policy::finalize_cancelled_replace_plans(&mut updated.fills, &mut updated.execution_plans);
            if !updated.config.dry_run {
                // D541: 실주문 체결 증가분마다 한 건의 알림 이벤트(수량은 이번 증가분).
                let mut fill_events = Vec::new();
                for fill in &updated.fills {
                    let previous = fills_before.iter().find(|old| old.id == fill.id).map_or(0, |old| old.quantity);
                    if fill.quantity <= previous { continue; }
                    let kind = if fill.is_broker_stop_ledger { "protective_exit" } else { "order_filled" };
                    fill_events.push(
                        new_event(
                            "order",
                            "info",
                            Some(&fill.stock_code),
                            Some(&fill.stock_name),
                            format!("{} 체결 {}주", if fill.side.eq_ignore_ascii_case("BUY") { "매수" } else { "매도" }, fill.quantity - previous),
                            false,
                            fill.order_id.clone(),
                        )
                        .alert(kind)
                        .with_fill(Some(money.to_display(fill.price)), Some(fill.quantity - previous)),
                    );
                }
                for event in fill_events {
                    push_event(&mut updated.events, event);
                }
            }
        }
        let mut next_rows =
            merge_stock_runtime_rows(&updated.config.stocks, updated.stocks.clone());
        if !updated.config.dry_run {
            super::ownership::rebuild_job_owned_state(
                &mut updated,
                &mut next_rows,
                &price_map,
                money,
            );
            // Ownership replays accounting; retain the once-only protection/slot projection.
            for row in &mut next_rows {
                if let Some(current) = updated.stocks.iter().find(|r| r.code.eq_ignore_ascii_case(&row.code)) {
                    row.protect = current.protect.clone();
                    row.daily_buys = current.daily_buys.clone();
                }
                super::protect_ledger::settle(row, &updated.fills);
            }
            let allow_reattach = broker_stop_eligible && !kill_switch
                && snapshot.runtime.status != "halted" && scope_block_reason.is_none();
            let settled_history = if protection_fill_deferred { &[][..] } else { order_history.as_slice() };
            for row in &mut next_rows {
                stop_cycle.settle_exit(self, &mut updated, &mut expected_revision, row,
                    (settled_history, &holdings_map), allow_reattach).await?;
            }
            if let Some((fill_event, strategy_qty_before)) = close_transition {
                let strategy_qty_after = next_rows
                    .iter()
                    .find(|row| row.code.eq_ignore_ascii_case(&fill_event.symbol))
                    .and_then(|row| row.strategy_qty)
                    .unwrap_or_default();
                if let Some(closed_event) = super::event_runtime::derive_position_closed_event(
                    &fill_event,
                    strategy_qty_before,
                    strategy_qty_after,
                )? {
                    if let Some(fill) = updated
                        .fills
                        .iter()
                        .rev()
                        .find(|fill| {
                            fill.stock_code.eq_ignore_ascii_case(&fill_event.symbol)
                                && fill.side.eq_ignore_ascii_case("SELL")
                                && fill.position_qty_after == Some(0)
                        })
                        .cloned()
                    {
                        super::research_feedback::capture_closed_outcome(
                            &mut updated.research_outcomes,
                            &updated.config,
                            &updated.currency,
                            &fill_event.symbol,
                            &updated.fills,
                            &fill,
                        );
                    }
                    // Persist this accepted lifecycle event in the same job
                    // snapshot as the applied fill. The serial runner evaluates
                    // it only after the current order_fill is marked processed.
                    let _ = super::event_runtime::accept_runtime_event(&mut updated, closed_event)?;
                }
            }
        }
        drop(_account_stage);
        let _decision_stage = enter(Stage::DecisionRisk);
        // 테마 E §1.5: when the strategy screens on `fund.*`, batch-load the whole
        // working set's fundamentals once and add cross-sectional `_pct`/`_z` keys
        // so universe value screens (top-decile ROE, cheapest PER) resolve.
        let working_set_fundamentals = if wants_fundamentals {
            load_working_set_fundamentals(&state, execution_market, &next_rows).await
        } else {
            HashMap::new()
        };
        let mut strategy_purchase_total = next_rows
            .iter()
            .map(|row| row.strategy_cost_amount.unwrap_or_default())
            .sum::<u64>();
        let mut strategy_market_total = next_rows
            .iter()
            .map(|row| row.strategy_market_value.unwrap_or_default())
            .sum::<u64>();
        // Buys queued earlier in THIS cycle, in the limit basis. Added to the
        // strategy's current holdings so the job-level total caps bound the whole
        // working set (so a universe ticker's many symbols share one budget within a
        // single cycle, not each seeing the full remaining limit).
        let mut cycle_committed_buys: u64 = 0;

        // ROAD-RISK-2/3/4: one backend-owned snapshot per exact broker account
        // and currency. Live mode uses the normalized account holdings (including
        // manual/other-job positions) once; dry-run uses this strategy's virtual
        // ledger. Providers/accounts are never added together.
        let risk_scope = format!(
            "{}:{}:{}",
            execution_provider,
            execution_profile,
            if execution_account.trim().is_empty() {
                "profile"
            } else {
                execution_account.trim()
            }
        );
        let risk_equity = if updated.config.dry_run {
            Some(updated.performance.current_equity)
        } else {
            balance_summary.as_ref()
                .and_then(|summary| actual_account_total_equity(summary, account_has_holdings))
        };
        let risk_holdings = if updated.config.dry_run {
            Some(next_rows
                .iter()
                .map(|row| {
                    (
                        row.code.clone(),
                        row.strategy_market_value.unwrap_or_default(),
                    )
                })
                .collect::<Vec<_>>())
        } else {
            live_risk_holdings(&holdings_map)
        };
        let mut risk_usage = if let (Some(equity), Some(risk_holdings)) = (risk_equity, risk_holdings) {
            super::portfolio_risk::build_risk_usage(
                &updated.config.risk_policy, &risk_scope, money.currency, equity, risk_holdings,
            )
        } else {
            // Preserve the last numeric observation; it cannot size a new BUY.
            let mut usage = updated.runtime.risk_usage.clone();
            usage.status = "unavailable".into();
            usage.blocked_reason = Some("계좌 미확인".into());
            usage
        };
        let (daily_entries, rejection_samples, rejection_rate_pct) =
            super::portfolio_risk::activity_usage(
                &updated.runtime.order_attempts,
                &updated.config.risk_policy,
                Utc::now().timestamp(),
                money,
            );
        risk_usage.daily_entry_orders = daily_entries;
        risk_usage.rejection_samples = rejection_samples;
        risk_usage.rejection_rate_pct = rejection_rate_pct;
        updated.runtime.risk_usage = risk_usage.clone();
        let activity_block_reason = super::portfolio_risk::activity_block_reason(
            &updated.config.risk_policy,
            daily_entries,
            rejection_samples,
            rejection_rate_pct,
        );

        // Portfolio-level circuit breakers (개선계획 테마 A: A5/A6/A7). Evaluated
        // once per cycle from the job's carried-in performance, then applied to
        // every new BUY this cycle. Exits are never gated. Opt-in: a job with no
        // limits set produces `Allow` and behaves exactly as before.
        // D540: YAML ↔ job conservative merge (same helper as `effective_policy_view`).
        let merged_risk =
            super::portfolio_risk::merge_portfolio_risk(&strategy_runtime.risk().policy, &updated.config);
        let portfolio_limits =
            super::portfolio_risk::PortfolioRiskLimits::from_merged(&merged_risk, &updated.config);
        // R5a: the reserve is always measured on total equity, independent of `position_limit_basis`.
        let reserve_pct = merged_risk.min_cash_reserve_pct.filter(|p| *p > 0.0);
        let cash_reserve = match (reserve_pct, risk_equity) {
            (Some(pct), Some(equity)) => Some(super::portfolio_risk::cash_reserve_amount(equity, pct)),
            _ => None,
        };
        let reserve_unconfirmed = reserve_pct.is_some() && cash_reserve.is_none();
        let portfolio_gate = if portfolio_limits.any_enabled() {
            // AU-W-COST-F3: unresolved fill costs are not 0 for the breakers —
            // their conservative bound comes off the equity they compare. F5:
            // day-start/peak are tracked on the same net basis (analytics.rs).
            let cost_reserve = next_rows
                .iter()
                .map(|row| row.strategy_cost_reserve.unwrap_or_default())
                .fold(0u64, u64::saturating_add);
            let risk_state = super::portfolio_risk::PortfolioRiskState {
                equity: updated.performance.current_equity.saturating_sub(cost_reserve),
                day_start_equity: updated.performance.day_start_equity,
                peak_equity: updated.performance.peak_equity,
                consecutive_losses: updated.performance.consecutive_losses,
            };
            let gate = super::portfolio_risk::evaluate_circuit_breakers(&portfolio_limits, &risk_state);
            // 실전 평가액 미확인: 판정 불가이므로 신규 진입 차단(이미 차단이면 그 사유 유지).
            match super::portfolio_risk::unconfirmed_equity_gate(
                &portfolio_limits, updated.config.dry_run, risk_equity,
            ) {
                Some(unconfirmed) if !gate.is_blocked() => unconfirmed,
                _ => gate,
            }
        } else {
            super::portfolio_risk::PortfolioRiskGate::Allow
        };
        // D541: 서킷이 새로 걸린 사이클에서만 한 번 알린다.
        super::portfolio_risk::record_trip_transition(&mut updated, &portfolio_gate);

        // A3: cap on the number of distinct symbols held at once. Count what is
        // already open at cycle start; new-symbol buys opened this cycle are
        // tallied as they are queued so the cap bounds the whole working set.
        let max_concurrent_positions = merged_risk.max_open_positions;
        let initial_open_positions: u64 = if max_concurrent_positions.is_some() {
            next_rows
                .iter()
                .filter(|row| {
                    row.strategy_qty.unwrap_or_default() > 0
                        || super::protect_ledger::pending(&updated.fills, &row.code).buy > 0
                })
                .count() as u64
        } else {
            0
        };
        let mut new_symbols_opened_this_cycle: u64 = 0;

        // L4: rebalance cadence — new entries only on the first cycle of each
        // period (exits/risk run every cycle). Continuous when no cadence set.
        let rebalance_period = updated
            .config
            .rebalance_cadence
            .as_deref()
            .and_then(|cadence| {
                super::portfolio_risk::rebalance_period_key(
                    chrono::Utc::now().timestamp(),
                    cadence,
                    money,
                )
            });
        let rebalance_allows_entry = match &rebalance_period {
            Some(period) => super::portfolio_risk::rebalance_due(
                period,
                updated.runtime.last_rebalance_period.as_deref(),
            ),
            None => true,
        };

        let selected_session = updated.config.market_session.clone().unwrap_or_default();
        let candle_session = selected_session.as_str();
        let candle_now = Utc::now();
        #[cfg(test)]
        let candle_now = super::history::TEST_CANDLE_NOW
            .try_with(|now| *now)
            .unwrap_or(candle_now);
        let minute_grid = || {
            let trading_date = crate::series_fetch::freshness::trading_date(
                candle_session, candle_now, true)?;
            let grid = crate::series_fetch::prepare_auxiliary_minute_grid(
                candle_session, trading_date)?;
            Ok::<_, String>((trading_date, grid))
        };
        let primary_minute_grid = crate::candle_time::minute_ncnt(&updated.config.signal_timeframe)
            .map(|_| minute_grid());
        let boundary_minute_grid = has_session_boundary_entrypoint.then(minute_grid);
        let primary_forming = match &strategy_runtime {
            ResolvedJobRuntime::Graph(plan) => super::history::primary_forming_requested(plan, &updated.config.signal_timeframe),
            _ => false,
        };
        let graph_needs_minute_self = match &strategy_runtime {
            ResolvedJobRuntime::Graph(plan) => {
                crate::graph_runtime::model::collect_indicator_series_refs(
                    plan,
                    &updated.config.signal_timeframe,
                )
                .into_iter()
                .any(|series| {
                    series.target == "self"
                        && crate::candle_time::minute_ncnt(&series.timeframe).is_some()
                })
            }
            _ => false,
        };
        let feed_batch_codes = if primary_minute_grid.is_some()
            || boundary_minute_grid.is_some()
            || graph_needs_minute_self
        {
            next_rows
                .iter()
                .map(|row| row.code.clone())
                .collect::<Vec<_>>()
        } else {
            Vec::new()
        };
        let listings: HashMap<_, _> = updated.config.stocks.iter().filter_map(|stock| {
            let listing = super::realtime_demand::confirmed_listing(&stock.exchange, &stock.exchange_name, !money.is_us())?;
            Some((stock.code.clone(), listing))
        }).collect();
        let feed_batch = crate::series_fetch::fetch_scoped_feed_minute_batch(
            &state,
            &feed_batch_codes,
            candle_session,
            candle_now,
            &listings,
        )
        .await;
        let scope = super::cycle::ObservationScope { data_root: &state.data_root, user_id, mode, workspace_kind, job_id };
        let minute_for = |code: &str, deadline| {
            // Every selected session, `daytime` included (D528), runs `1m` continuity repair
            // for the readiness proof, mirroring `job_protection_keys`.
            let coordinate = listings.get(code)
                .and_then(|listing| crate::series_fetch::minute_coordinate(code, listing, candle_session));
            let feed = feed_batch.get(code);
            let state = state.as_ref();
            let scope = &scope;
            async move {
                match coordinate {
                    Some(coordinate) => self.minute_readiness(state, scope, &coordinate, feed,
                        super::history::MinuteEvaluation { at: candle_now, deadline, wake_on_repair }).await,
                    None => Ok(None),
                }
            }
        };
        let mut minute_views = HashMap::<String, Result<Option<super::history::MinuteReadiness>, String>>::new();
        let mut protection_alerts = HashSet::new();
        // equity_pct 손절 분모(계좌 총자산)가 확인되지 않아 보류·차단된 사유(계좌 현황 note, 사이클당 1회 critical 이벤트).
        let mut equity_gate_note: Option<String> = None;
        // 보유 종목의 equity_pct 손절 보류 경고는 사이클당 1회, 계좌 note 에서도 매수 차단 사유보다 우선한다.
        let mut equity_hold_alerted = false;
        // F1: finish quote-only protection AND its existing order execution before
        // any symbol, auxiliary or correlation history can wait on broker/OWNER.
        let mut protection_attempted = HashSet::new();
        for protection_only in [true, false] {
            let history_deadline =
                tokio::time::Instant::now() + super::history::CYCLE_HISTORY_BUDGET;
            let mut pending_orders: Vec<PendingOrderCandidate> = Vec::new();
            if protection_only
                && next_rows.iter().any(|row| {
                    row.strategy_qty.unwrap_or_default() > 0
                        && !price_map
                            .get(&row.code.to_uppercase())
                            .is_some_and(gateway_price_is_fresh)
                })
            {
                for quote in fetch_gateway_batch_prices(
                    &state.http,
                    &state.gateway_internal_url,
                    user_id,
                    "prod",
                    &updated.config.stocks,
                )
                .await
                .unwrap_or_default()
                {
                    price_map.insert(quote.stock_code.to_uppercase(), quote);
                }
            }
            let row_count = next_rows.len();
            let start = if protection_only || row_count == 0 {
                0
            } else {
                updated.runtime.history_next_start % row_count
            };
            let mut first_deferred = None;
            for offset in 0..row_count {
                let row_index = (start + offset) % row_count;
                let row = &mut next_rows[row_index];
                let stock_code = row.code.clone();
                let normalized_code = stock_code.to_uppercase();
                if stop_blocked.contains(&normalized_code) {
                    continue;
                }
                if (protection_only || param_error_protection_only.is_some())
                    && row.strategy_qty.unwrap_or_default() == 0
                {
                    continue;
                }
                if !protection_only && protection_attempted.contains(&normalized_code) {
                    continue;
                }
                if !protection_only
                    && runtime_event
                        .map(|record| !record.event.symbol.eq_ignore_ascii_case(&stock_code))
                        .unwrap_or(false)
                {
                    super::freshness::observe_protection(
                        row,
                        &updated.config,
                        price_map.get(&normalized_code),
                        Utc::now(),
                        &mut updated.events,
                        &mut protection_alerts,
                    );
                    continue;
                }
                // This stock is really evaluated from here on. A decision record from an earlier
                // cycle must never explain this one, so it is cleared before every early exit of
                // the evaluation, but never for a stock the loop skips above (another symbol's
                // event cycle, stop-blocked, protection-only without a position).
                row.last_explain = None;
                super::protect_ledger::sync_slots(row, &updated.fills, &today);
                super::protect_ledger::settle(row, &updated.fills);
                let through = super::protect_ledger::pending_fill_cutoff(&updated, &stock_code, runtime_event.map(|r| r.dedupe_key.as_str()), candle_now);
                let symbol_fill_deferred = protection_fill_deferred && runtime_event.is_none_or(|r| r.event.symbol.eq_ignore_ascii_case(&stock_code));
                let intraday_signal = crate::candle_time::minute_ncnt(&updated.config.signal_timeframe).is_some();
                if !protection_only && tokio::time::Instant::now() >= history_deadline && first_deferred.is_none() {
                    first_deferred = Some(row_index);
                    updated.runtime.history_next_start = row_index;
                }
                let minute_view = if !protection_only && (intraday_signal || graph_needs_minute_self) {
                    if let Some(view) = minute_views.get(&stock_code) {
                        view.clone()
                    } else {
                        let view = minute_for(&stock_code, history_deadline).await;
                        minute_views.insert(stock_code.clone(), view.clone());
                        view
                    }
                } else { Ok(None) };
                if minute_view.as_ref().is_err_and(|error| error == super::history::MINUTE_BOUNDARY_PENDING) {
                    row.last_signal_action = Some(action_label(&Action::Hold).into());
                    row.last_signal_reason = Some("분봉 마감 확인 대기".into());
                    row.last_signal_strength = Some(0.0);
                    row.last_signal_at = Some(now_rfc3339());
                    continue;
                }
                let protect_bull = advance_protection(&state, &updated, row, &protect_config, money, candle_session, through, protection_only, symbol_fill_deferred).await;
                let (
                    candles,
                    candle_source_error,
                    required_candle_end,
                    boundary_evidence,
                    primary_clocks,
                    closed_count,
                    readiness,
                ) = if protection_only {
                    (
                        Vec::new(),
                        None,
                        Err("protection_only".to_string()),
                        None,
                        super::order_candle_guard::RowClocks::new(),
                        0,
                        None,
                    )
                } else {
                    let _history_stage = enter(Stage::StoreHistory);
                    let readiness = minute_view.as_ref().ok().copied().flatten();
                    let history = super::history::fetch_for_minute_input(
                        &state,
                        &stock_code,
                        "self",
                        &updated.config.signal_timeframe,
                        candle_session,
                        candle_now,
                        super::history::MinuteInput {
                            minimum_bars: match super::history::runtime_minimum(&strategy_runtime, &updated.config) {
                                Ok(minimum) => minimum,
                                Err(error) => { row.last_signal_reason = Some(error); continue; }
                            },
                            deadline: Some(history_deadline),
                            readiness,
                        },
                    )
                    .await;
                    if first_deferred.is_none() && tokio::time::Instant::now() >= history_deadline {
                        // The request consumed the budget; next untouched row gets priority.
                        updated.runtime.history_next_start = (row_index + 1) % row_count;
                    }
                    let (mut candles, mut clocks, mut candle_source_error, required_candle_end) = match history
                    {
                        Ok(response) => {
                            let health = super::history::entry_health(&response);
                            let required = response.last_required_closed_ts.ok_or_else(|| {
                                "필요한 확정 봉이 아직 없습니다".to_string()
                            });
                            let (candles, clocks) = super::history::observed_history_rows(response.bars, primary_forming);
                            (candles, clocks, health.err(), required)
                        }
                        Err(error) => (Vec::new(), super::order_candle_guard::RowClocks::new(), Some(error.clone()), Err(error)),
                    };
                    if let Err(error) = minute_view {
                        candle_source_error = Some(match candle_source_error {
                            Some(source_error) => format!("{error} · {source_error}"),
                            None => error,
                        });
                    }
                    if readiness.is_none() && runtime_event.is_some_and(|record| super::event_runtime::is_continuity_wakeup(&record.event)) {
                        candle_source_error.get_or_insert_with(|| "continuity_wakeup_unverified".into());
                    }
                    drop(_history_stage);
                    let _forming_stage = enter(Stage::FormingCandles);
                    // Adopt realtime minute buckets with their own receipt evidence.
                    let raw_feed_1m = if intraday_signal || has_session_boundary_entrypoint {
                        match feed_batch
                            .get(&stock_code)
                            .cloned()
                            .unwrap_or_else(|| Err("batch_result_missing".into()))
                        {
                            Ok(series) => match series.into_checked_bars() {
                                Ok(bars) => bars,
                                Err(error) => {
                                    if intraday_signal {
                                        tracing::warn!(code = %stock_code, %error, "forming candle source error");
                                        candle_source_error.get_or_insert_with(|| super::observation_inputs::forming_failure_text(&error));
                                    }
                                    Vec::new()
                                }
                            },
                            Err(error) => {
                                if intraday_signal {
                                    tracing::warn!(code = %stock_code, %error, "forming candle source error");
                                    candle_source_error.get_or_insert_with(|| super::observation_inputs::forming_failure_text(&error));
                                }
                                Vec::new()
                            }
                        }
                    } else {
                        Vec::new()
                    };
                    let feed_1m = if intraday_signal {
                        let validated = primary_minute_grid
                            .as_ref()
                            .ok_or_else(|| {
                                "분봉 시간표를 확인하지 못했습니다".to_string()
                            })
                            .and_then(|prepared| prepared.as_ref().map_err(Clone::clone))
                            .and_then(|(trading_date, grid)| {
                                crate::series_fetch::validate_auxiliary_feed_minutes_with_grid(
                                    grid,
                                    &stock_code,
                                    candle_session,
                                    *trading_date,
                                    &raw_feed_1m,
                                    &updated.config.signal_timeframe,
                                    candle_now.timestamp(),
                                )
                            });
                        match validated {
                            Ok(bars) => bars,
                            Err(error) => {
                                candle_source_error.get_or_insert(error);
                                Vec::new()
                            }
                        }
                    } else {
                        Vec::new()
                    };
                    if let Some(Ok(feed)) = feed_batch.get(&stock_code).filter(|_| !feed_1m.is_empty()) {
                        candles = super::history::merge_observed_minutes(
                            candles, &mut clocks, &feed_1m, &updated.config.signal_timeframe, feed,
                            candle_session, candle_now.timestamp(),
                        )?;
                    }
                    let mut boundary_evidence = boundary_minute_grid
                        .as_ref()
                        .and_then(|prepared| prepared.as_ref().ok())
                        .and_then(|(trading_date, grid)| {
                            crate::series_fetch::validate_auxiliary_feed_minutes_with_grid(
                                grid,
                                &stock_code,
                                candle_session,
                                *trading_date,
                                &raw_feed_1m,
                                "1m",
                                candle_now.timestamp(),
                            )
                            .ok()
                        })
                        .and_then(|bars| bars.last().copied())
                        .map(|bar| crate::session_evaluation::BoundaryEvidence {
                            axis: session_definition.axis.clone(),
                            completed_at: bar.ts.saturating_add(60),
                            available_at: candle_now.timestamp(),
                            source: "validated_exact_axis_1m".to_string(),
                        });
                    if boundary_evidence.is_none() {
                        if let Some(record) =
                            runtime_event.filter(|record| record.event.kind == "quote_tick")
                        {
                            if let (Ok(event_at), Ok(received_at)) = (
                                chrono::DateTime::parse_from_rfc3339(&record.event.event_at),
                                chrono::DateTime::parse_from_rfc3339(&record.event.received_at),
                            ) {
                                boundary_evidence =
                                    Some(crate::session_evaluation::BoundaryEvidence {
                                        axis: session_definition.axis.clone(),
                                        completed_at: event_at.timestamp(),
                                        available_at: received_at.timestamp(),
                                        source: "validated_exact_axis_quote_tick".to_string(),
                                    });
                            }
                        }
                    }

                    let key = match super::history::coordinate(
                        &state.data_root, &stock_code, "self", &updated.config.signal_timeframe, candle_session,
                    ) {
                        Ok(key) => key,
                        Err(error) => { row.last_signal_reason = Some(error); continue; }
                    };
                    let closed_count = super::history::closed_prefix_len_with_timing(
                        &key,
                        &candles,
                        Some(&clocks),
                        candle_now,
                        updated.config.us_daily_signal_timing,
                    )?;
                    let daily_signal = matches!(
                        crate::series_fetch::normalize_signal_timeframe(
                            &updated.config.signal_timeframe
                        )
                        .as_str(),
                        "1d" | "1w" | "1mo" | "1y"
                    );
                    let last_closed = closed_count
                        .checked_sub(1)
                        .and_then(|index| candles.get(index))
                        .map(|candle| candle.ts);
                    let required_candle_end = if daily_signal {
                        // 일/주/월/년봉은 after_settlement 재계산 결과만 쓴다.
                        // 구 ET 16:00 `last_required_closed_ts` 폴백 금지.
                        last_closed
                            .ok_or_else(|| "필요한 확정 봉이 아직 없습니다".to_string())
                    } else {
                        last_closed.map(Ok).unwrap_or(required_candle_end)
                    };
                    if let Some(tick) = quote_tick.as_ref().filter(|_| primary_forming) {
                        let mut forming = candles.split_off(closed_count);
                        super::quote_runtime::apply_quote_to_forming_bar(&mut forming, &updated.config.signal_timeframe, tick)?;
                        for bar in forming {
                            let (start, end) = crate::history_cache::bar_timing_for_us_daily_signal(
                                &key,
                                bar.ts,
                                updated.config.us_daily_signal_timing,
                            ).map_err(|e| e.to_string())?;
                            if start <= candle_now.timestamp() && candle_now.timestamp() < end {
                                if start <= tick.event_epoch && tick.event_epoch < end {
                                    clocks.insert(bar.ts, tick.received_at_millis);
                                }
                                candles.push(bar);
                            }
                        }
                    }
                    if !primary_forming { candles.truncate(closed_count); }
                    if candle_source_error.is_none() {
                        candle_source_error = super::history::require_primary_forming(primary_forming, &candles, closed_count).err();
                    }
                    drop(_forming_stage);
                    (
                        candles,
                        candle_source_error,
                        required_candle_end,
                        boundary_evidence,
                        clocks,
                        closed_count,
                        readiness,
                    )
                };
                let market_price = resolve_runtime_price(
                    price_map.get(&normalized_code),
                    candles
                        .last()
                        .map(|candle| candle.close)
                        .unwrap_or_default(),
                );
                // B6: did `market_price` come from a live quote, or fall back to a
                // (possibly stale) candle close? Used to gate limit live orders.
                let price_is_live = price_map
                    .get(&normalized_code)
                    .map(|q| gateway_price_is_fresh(q) && q.price.is_finite() && q.price > 0.0)
                    .unwrap_or(false);
                let signal_candles = candles.as_slice();
                // R5a/B3: ATR·변동성 사이징은 확정 봉만 쓴다(형성 봉 제외).
                let closed_signal_candles = super::portfolio_risk::closed_sizing_candles(signal_candles, closed_count);
                let mut order_candle_inputs = if protection_only {
                    super::order_candle_guard::Inputs::default()
                        .with_us_daily_signal_timing(updated.config.us_daily_signal_timing)
                } else {
                    super::order_candle_guard::Inputs::primary(
                        &updated.config.signal_timeframe, signal_candles, candle_source_error.clone().map_or(Ok(()), Err),
                    )
                    .with_us_daily_signal_timing(updated.config.us_daily_signal_timing)
                };
                order_candle_inputs.set_primary_clocks(primary_clocks.clone());
                order_candle_inputs.set_minute_readiness(readiness);
                let candle_health = candle_source_error.map_or_else(
                    || if readiness.is_some() && crate::candle_time::minute_ncnt(&updated.config.signal_timeframe).is_some() {
                        order_candle_inputs.check(&state.data_root, &stock_code, candle_session, candle_now)
                    } else {
                        crate::series_fetch::freshness::check(&candles, &required_candle_end)
                    },
                    Err,
                );
                if let Err(reason) = &candle_health { order_candle_inputs.mark_unavailable(reason.clone()); }
                let candle_ts = signal_candles.last().map(|c| c.ts).unwrap_or_default();
                let process_started_at = updated
                    .runtime
                    .observation_context
                    .as_ref()
                    .map(|context| context.activated_at_ms.div_euclid(1_000))
                    .unwrap_or_else(|| candle_now.timestamp());
                let session_context = crate::session_evaluation::SessionEvaluationContext::live(
                    &state.data_root,
                    candle_session,
                    candle_now.timestamp(),
                    process_started_at,
                    boundary_evidence,
                )?
                .with_grace_seconds(
                    crate::candle_time::minute_ncnt(&updated.config.signal_timeframe)
                        .map_or(0, |mins| i64::from(mins) * 60),
                )
                .scoped(&updated.config.id, &stock_code);
                row.name = if row.name.trim().is_empty() {
                    price_map
                        .get(&normalized_code)
                        .map(|item| item.stock_name.clone())
                        .filter(|value| !value.trim().is_empty())
                        .or_else(|| {
                            holdings_map
                                .get(&normalized_code)
                                .map(|item| item.stock_name.clone())
                        })
                        .unwrap_or_else(|| lookup_stock_name(&updated.config.stocks, &stock_code))
                } else {
                    row.name.clone()
                };
                if row.exchange_name.trim().is_empty() {
                    row.exchange_name = infer_stock_exchange_name(row, &updated.config.stocks);
                }
                let old_strategy_cost = row.strategy_cost_amount.unwrap_or_default();
                let old_strategy_market = row.strategy_market_value.unwrap_or_default();
                refresh_strategy_row_metrics(row, market_price, money);
                strategy_purchase_total = strategy_purchase_total
                    .saturating_sub(old_strategy_cost)
                    .saturating_add(row.strategy_cost_amount.unwrap_or_default());
                strategy_market_total = strategy_market_total
                    .saturating_sub(old_strategy_market)
                    .saturating_add(row.strategy_market_value.unwrap_or_default());
                // Strategy ownership is the decision quantity. The whole-account
                // holding can include manual or other-job shares and is only a
                // broker-side sell ceiling later in this cycle.
                let decision_holding_qty = row.strategy_qty.unwrap_or_default();
                let owned_pending = super::protect_ledger::pending(&updated.fills, &stock_code);
                let pending_qty = owned_pending.buy.saturating_add(owned_pending.sell);
                let sizing = if updated.config.dry_run {
                    Some(build_virtual_position_sizing_snapshot(
                        &updated.config,
                        row,
                        &execution_settings.costs.for_stock(&stock_code, None),
                        updated.performance.cash_balance,
                        updated
                            .performance
                            .cash_balance
                            .saturating_add(strategy_purchase_total),
                        updated
                            .performance
                            .cash_balance
                            .saturating_add(strategy_market_total),
                        market_price,
                        money,
                    ))
                } else {
                    balance_summary.as_ref().and_then(|summary| build_position_sizing_snapshot(
                        &updated.config,
                        &execution_settings.costs.for_stock(&stock_code, None),
                        holdings_map.get(&normalized_code),
                        summary,
                        account_has_holdings,
                        market_price,
                        money,
                    ))
                };
                row.last_price = if market_price.is_finite() && market_price > 0.0 {
                    Some(market_price)
                } else {
                    candles.last().map(|c| c.close)
                };
                if row.curve_base_price.is_none() {
                    row.curve_base_price = row
                        .last_price
                        .map(|price| money.to_ledger(price))
                        .filter(|value| *value > 0);
                }
                row.holding_qty = Some(decision_holding_qty);
                let protective_exit = if protection_only {
                    super::freshness::observe_protection_exit(
                        row,
                        &updated.config,
                        price_map.get(&normalized_code),
                        Utc::now(),
                        &mut updated.events,
                        &mut protection_alerts,
                    )
                } else {
                    None
                };
                let protective_reason = protective_exit.map(|(reason, _)| reason);
                // An orphan cancellation uses the same journal and proof,
                // but carries no decision-input expiry.
                if !updated.config.dry_run && decision_holding_qty == 0
                    && super::protect_ledger::mismatch(&updated, &stock_code).is_none()
                    && row.broker_stop_order_no.is_some()
                {
                    if row.broker_stop_protection.as_ref().is_none_or(|state| !state.blocks_new_intents()) {
                        if let Err(error) = stop_cycle.cancel(self, &mut updated, &mut expected_revision, row, ("", 0), true).await {
                            broker_stop::record_symbol_failure(row, error)?;
                            stop_blocked.insert(normalized_code.clone());
                        }
                    }
                    continue;
                }
                row.pending_qty = Some(pending_qty);
                let holding = holdings_map.get(&normalized_code);
                row.holding_eval_amount = sizing.as_ref().map(|s| s.holding_eval_amount)
                    .or_else(|| holding.and_then(|h| h.eval_amount));
                row.holding_purchase_amount = sizing.as_ref().map(|s| s.holding_purchase_amount)
                    .or_else(|| holding.and_then(|h| h.avg_price.map(|price| price.saturating_mul(h.quantity))));
                row.holding_ratio_pct = sizing.as_ref().and_then(|s| s.holding_ratio_pct);
                row.holding_ratio_basis = Some(normalize_position_limit_basis(&updated.config.position_limit_basis));
                let before_state = capture_runtime_state(row);
                if !protection_only {
                    refresh_runtime_context(row, &updated.config, signal_candles, market_price);
                }
                let after_state = capture_runtime_state(row);
                for message in runtime_state_transition_messages(&before_state, &after_state) {
                    push_event(
                        &mut updated.events,
                        new_event(
                            "state",
                            "info",
                            Some(&row.code),
                            Some(&row.name),
                            message,
                            updated.config.dry_run,
                            None,
                        ),
                    );
                }
                let mut account_equity_gate: Option<super::account_equity::AccountEquity> = None;
                let mut graph_post_fill_state_updates = BTreeMap::new();
                let mut graph_order_size = crate::graph_runtime::interpreter::GraphOrderSize::Full;
                let mut graph_position_adjustment = false;
                let mut graph_protective_exit = false;
                let _graph_stage = enter(Stage::IndicatorsGraph);
                let observed_signal_candles = match &candle_health {
                    Ok(()) => super::observation_inputs::observed_rows(
                        &updated,
                        &normalized_code,
                        signal_candles,
                        observation_facts.get(&normalized_code),
                    ),
                    Err(reason) => Err(super::observation_inputs::source_failure(reason)),
                };
                let signal = if protection_only || protection_fill_deferred {
                    strategy::SignalResult {
                        code: stock_code.clone(),
                        name: row.name.clone(),
                        strength: 0.0,
                        reason: "보유 종목 보호 조건만 확인합니다".into(),
                        action: Action::Hold,
                    }
                } else if let Some(reason) = candle_health.as_ref().err().filter(|_| {
                    runtime_event.is_some_and(|record| super::event_runtime::is_continuity_wakeup(&record.event))
                }) {
                    strategy::SignalResult { code:stock_code.clone(), name:row.name.clone(), strength:0.0,
                        reason:reason.clone(), action:Action::Hold }
                } else if primary_forming && closed_count == candles.len() {
                    strategy::SignalResult {
                        code: stock_code.clone(), name: row.name.clone(), strength: 0.0,
                        reason: "필요한 기본 형성 봉이 없습니다".into(), action: Action::Hold,
                    }
                } else {
                    match &strategy_runtime {
                        ResolvedJobRuntime::Legacy {
                            entry,
                            trading,
                            exit, ..
                        } => {
                            let input_health =
                                observed_signal_candles
                                    .as_ref()
                                    .ok()
                                    .map_or(Ok(()), |input| {
                                        super::history::legacy_input_health(
                                            &strategy_runtime,
                                            &updated.config.signal_timeframe,
                                            input,
                                        )
                                    });
                            match input_health {
                                Err(reason) => strategy::SignalResult {
                                    code: stock_code.clone(),
                                    name: row.name.clone(),
                                    action: Action::Hold,
                                    strength: 0.0,
                                    reason,
                                },
                                Ok(()) => strategy::evaluate_staged_observed(
                                    &stock_code,
                                    observed_signal_candles.clone(),
                                    entry.as_ref(),
                                    trading.as_ref(),
                                    exit.as_ref(),
                                    decision_holding_qty,
                                ),
                            }
                        }
                        ResolvedJobRuntime::Graph(plan) => {
                            let observed_ok = observed_signal_candles.as_ref().ok().copied();
                            let graph_candles = observed_signal_candles.unwrap_or(signal_candles);
                            let trimmed = signal_candles.len() - graph_candles.len();
                            // Auxiliary series (other timeframes, indexes, benchmarks) are loaded
                            // and freshness-registered first, so the dependency guard can judge
                            // each node by what was actually received, not by a blanket refusal.
                            let series_result = super::history::context(
                                &state,
                                crate::series_fetch::RuntimeSeriesContextRequest {
                                    plan,
                                    symbol: &stock_code,
                                    base_timeframe: &updated.config.signal_timeframe,
                                    base_candles: graph_candles,
                                    market_session: updated.config.market_session.as_deref(),
                                    feed_batch: Some(&feed_batch),
                                    now: candle_now,
                                    us_daily_signal_timing: updated.config.us_daily_signal_timing,
                                    base_clocks: Some(&primary_clocks),
                                },
                                Some(history_deadline),
                                Some(&mut order_candle_inputs),
                            )
                            .await;
                            // Primary conditions are re-anchored to the last closed bar first, so the
                            // guard checks the same offsets the interpreter will actually read
                            // (a forming bar at the end moves every closed read one bar back).
                            let mut aligned_plan = (**plan).clone();
                            super::history::align_primary_condition_cursors(
                                &mut aligned_plan, &updated.config.signal_timeframe, graph_candles, closed_count.saturating_sub(trimmed),
                            );
                            let guarded_plan =
                                crate::graph_runtime::interpreter::guard_observation_dependencies(
                                    &aligned_plan,
                                    &updated.config.signal_timeframe,
                                    observed_ok,
                                    series_result.as_ref().ok(),
                                );
                            let plan = &guarded_plan;
                            seed_graph_state_defaults(row, &plan.state_defaults);
                            // 총자산은 표시 통화 단위로 매 평가마다 덮어쓴다. 미확인·낡음이면
                            // Null 로 지워 이전 사이클 값이 손절 분모로 남지 않게 한다.
                            let account_equity = if updated.config.dry_run {
                                super::account_equity::dry_run_account_equity(
                                    updated.performance.cash_balance, strategy_market_total, money, Utc::now(),
                                )
                            } else {
                                super::account_equity::live_account_equity(
                                    balance_summary.as_ref(), account_has_holdings, money, Utc::now(),
                                )
                            };
                            crate::graph_runtime::state::sync_account_equity(row, account_equity.display());
                            if plan.requires_account_equity() {
                                account_equity_gate = Some(account_equity);
                            }
                            match series_result {
                                Ok(series_context) => {
                                    let mut benchmark_errors = series_context
                                        .benchmark_errors
                                        .iter()
                                        .map(|(node_id, error)| format!("{node_id}: {error}"))
                                        .collect::<Vec<_>>();
                                    benchmark_errors.sort();
                                    if !benchmark_errors.is_empty() {
                                        tracing::warn!(code = %stock_code, errors = %benchmark_errors.join("; "), "beta/alpha benchmark unavailable");
                                        let reason =
                                            "베타·알파 비교 지수 자료를 받지 못했습니다".to_string();
                                        order_candle_inputs.mark_unavailable(reason.clone());
                                        push_event(
                                            &mut updated.events,
                                            new_event(
                                                "signal",
                                                "warning",
                                                Some(&row.code),
                                                Some(&row.name),
                                                reason.clone(),
                                                updated.config.dry_run,
                                                None,
                                            ),
                                        );
                                        strategy::SignalResult {
                                            code: stock_code.clone(),
                                            name: row.name.clone(),
                                            strength: 0.0,
                                            reason,
                                            action: Action::Hold,
                                        }
                                    } else {
                                        // 테마 E §1.5 Layer1: load per-symbol fundamentals for
                                        // `fund.*` sources, but only when the plan actually
                                        // references them (skips the fetch for price-only
                                        // strategies). Cached per symbol per KST day.
                                        let fundamentals = working_set_fundamentals
                                            .get(&normalized_code)
                                            .cloned()
                                            .unwrap_or_default();
                                        // The bar the conditions really judge: the closed prefix, unless a
                                        // condition explicitly reads the forming bar.
                                        let explain_eval_len = if primary_forming {
                                            graph_candles.len()
                                        } else {
                                            closed_count.saturating_sub(trimmed).min(graph_candles.len())
                                        };
                                        let (graph_result, graph_explain) = if let Some(record) = runtime_event {
                                            let graph_event =
                                                super::event_runtime::to_graph_event(&record.event);
                                            evaluate_graph_plan_for_event_with_session_context_explained(
                                                plan,
                                                row,
                                                graph_candles,
                                                Some(&series_context),
                                                &fundamentals,
                                                &graph_event,
                                                &session_context,
                                                updated.config.dry_run,
                                                explain_eval_len,
                                            )
                                        } else {
                                            evaluate_graph_plan_with_session_context_explained(
                                                plan,
                                                row,
                                                graph_candles,
                                                Some(&series_context),
                                                &fundamentals,
                                                &session_context,
                                                updated.config.dry_run,
                                                explain_eval_len,
                                            )
                                        };
                                        // Kept even when the evaluation failed, so an erroring condition is visible.
                                        row.last_explain = Some(graph_explain);
                                        let graph_signal = graph_result?;
                                        if !graph_signal.immediate_state_updates.is_empty() {
                                            let (session_events, ordinary): (
                                                BTreeMap<_, _>,
                                                BTreeMap<_, _>,
                                            ) = graph_signal
                                                .immediate_state_updates
                                                .iter()
                                                .map(|(key, value)| (key.clone(), value.clone()))
                                                .partition(|(key, _)| {
                                                    key.starts_with("__n2_session_event::")
                                                });
                                            apply_graph_state_updates(row, &session_events);
                                            if !matches!(graph_signal.action, Action::Buy)
                                                || (candle_health.is_ok()
                                                    && price_is_live
                                                    && price_map
                                                        .get(&normalized_code)
                                                        .is_some_and(gateway_price_is_fresh))
                                            {
                                                apply_graph_state_updates(row, &ordinary);
                                            }
                                        }
                                        graph_post_fill_state_updates =
                                            graph_signal.post_fill_state_updates;
                                        graph_order_size = graph_signal.size;
                                        graph_position_adjustment =
                                            graph_signal.position_adjustment;
                                        graph_protective_exit = graph_signal.protective_risk_exit;
                                        strategy::SignalResult {
                                            code: stock_code.clone(),
                                            name: row.name.clone(),
                                            strength: match graph_signal.action {
                                                Action::Buy => 1.0,
                                                Action::Sell => -1.0,
                                                Action::Hold => 0.0,
                                            },
                                            reason: graph_signal.reason,
                                            action: graph_signal.action,
                                        }
                                    }
                                }
                                Err(err) => {
                                    order_candle_inputs.mark_unavailable(err.clone());
                                    tracing::warn!(code = %stock_code, %err, "graph series context error");
                                    push_event(
                                        &mut updated.events,
                                        new_event(
                                            "signal",
                                            "warning",
                                            Some(&row.code),
                                            Some(&row.name),
                                            "전략 계산에 필요한 시세 자료를 받지 못했습니다".to_string(),
                                            updated.config.dry_run,
                                            None,
                                        ),
                                    );
                                    strategy::SignalResult {
                                        code: stock_code.clone(),
                                        name: row.name.clone(),
                                        strength: 0.0,
                                        reason: "전략 계산에 필요한 시세 자료를 받지 못했습니다".to_string(),
                                        action: Action::Hold,
                                    }
                                }
                            }
                        }
                    }
                };
                drop(_graph_stage);
                // Auxiliary graph reads can outlive the batch quote's ten-second
                // lease. Recheck before publishing BUY, not only before transport.
                let quote_still_fresh = price_is_live
                    && price_map
                        .get(&normalized_code)
                        .is_some_and(gateway_price_is_fresh);
                if price_is_live && !quote_still_fresh {
                    super::freshness::observe_protection(
                        row,
                        &updated.config,
                        price_map.get(&normalized_code),
                        Utc::now(),
                        &mut updated.events,
                        &mut protection_alerts,
                    );
                }
                let price_is_live = quote_still_fresh;
                let signal = super::freshness::entry_signal(signal, &candle_health, price_is_live);
                let signal = if matches!(signal.action, Action::Buy) {
                    let entry_check = if crate::candle_time::minute_ncnt(
                        &updated.config.signal_timeframe,
                    )
                    .is_some()
                    {
                        session_context.entry_allowed_for_intraday_evaluation(updated.config.dry_run)
                    } else {
                        session_context.entry_allowed_for_evaluation(updated.config.dry_run)
                    };
                    match entry_check {
                        Ok(()) => signal,
                        Err(reason) => strategy::SignalResult {
                            code: signal.code,
                            name: signal.name,
                            strength: 0.0,
                            reason,
                            action: Action::Hold,
                        },
                    }
                } else {
                    signal
                };
                // Orders only after activation: a strategy Buy/Sell is placed only when the
                // evaluated bar's canonical settlement is at or after
                // `max(activated_at, effective_start)`. Bars confirmed before the activation
                // are indicator warmup, never an order trigger (a daily bar settled at
                // 15:30 cannot buy after a 16:00 activation). Protective exits (stop, target,
                // trailing, break-even, force exit, broker stops) do not pass through
                // `signal` and are never held back by this gate.
                // A held position's protective exit from a triggered `risk` node (stop loss, take
                // profit, trailing stop, break-even, time stop) is exempt; a plain strategy
                // Sell or any Buy is not.
                let protective_exit_of_held = matches!(signal.action, Action::Sell)
                    && graph_protective_exit
                    && decision_holding_qty > 0;
                // With an unhealthy candle source there is no evaluated bar to judge; the order
                // candle guard below blocks the order and records the visible risk event, so the
                // gate must not turn the signal into a silent Hold first.
                let signal = if protection_only || (signal_candles.is_empty() && candle_health.is_err()) {
                    signal
                } else {
                    let gate = super::observation_inputs::activation_gate(
                        &signal.action,
                        protective_exit_of_held,
                        super::observation_inputs::order_gate_ms(
                            &updated, &normalized_code, observation_facts.get(&normalized_code),
                        )
                        .map_err(|_| "관찰 시작 대기 중이라 주문하지 않습니다".to_string()),
                        || {
                            let last = signal_candles.last().ok_or_else(|| "평가한 봉이 없어 주문하지 않습니다".to_string())?;
                            let key = super::history::coordinate(
                                &state.data_root, &stock_code, "self", &updated.config.signal_timeframe, candle_session,
                            )?;
                            let (_, settled) = crate::history_cache::bar_timing_for_us_daily_signal(
                                &key, last.ts, updated.config.us_daily_signal_timing,
                            ).map_err(|e| e.to_string())?;
                            Ok(settled.saturating_mul(1000))
                        },
                    );
                    match gate {
                        Ok(()) => signal,
                        Err(reason) => strategy::SignalResult {
                            code: signal.code, name: signal.name, strength: 0.0,
                            reason, action: Action::Hold,
                        },
                    }
                };
                let signal = if param_error_protection_only.is_some()
                    && matches!(signal.action, Action::Buy)
                {
                    strategy::SignalResult {
                        code: signal.code,
                        name: signal.name,
                        strength: 0.0,
                        reason: "전략 파라미터 오류로 보호 전용 실행 중입니다".into(),
                        action: Action::Hold,
                    }
                } else {
                    signal
                };
                row.last_signal_action = Some(action_label(&signal.action).to_string());
                row.last_signal_reason = Some(signal.reason.clone());
                // The record states the decision actually taken (after freshness / activation gates).
                if let Some(explain) = row.last_explain.as_mut() {
                    explain.signal_action = action_label(&signal.action).to_ascii_lowercase();
                    explain.signal_reason = signal.reason.clone();
                }
                row.last_signal_strength = Some(signal.strength);
                row.last_signal_at = Some(now_rfc3339());
                // 총자산 분모가 없는 `equity_pct` 계획. 시세·봉은 신선하므로 보유 포지션의
                // 일반 청산·보호 손절가·증권사 보호 주문은 막지 않는다(막으면 포지션이 갇힌다).
                // 다만 equity_pct 손절이 조용히 "신호 없음" 이 되지 않도록 보류를 드러낸다.
                let equity_gate_block = account_equity_gate
                    .as_ref()
                    .and_then(|gate| gate.buy_block_reason());
                if let Some(reason) = equity_gate_block {
                    // 청산 신호(Sell)가 아니면(관망·추가 매수 신호 모두) 손절 보류를 드러낸다.
                    if decision_holding_qty > 0 && !protection_only && !matches!(signal.action, Action::Sell) {
                        row.last_signal_reason = Some(if matches!(signal.action, Action::Hold) {
                            format!("equity_pct 손절 보류 — {reason}")
                        } else {
                            format!("{} · equity_pct 손절 보류 — {reason}", signal.reason)
                        });
                        let note = "계좌 총자산 미확인/지연으로 equity_pct(총자본 대비) 손절 판정이 보류되었습니다. 신규 매수는 차단되며 일반 청산·보호 손절가·증권사 보호 주문은 유지됩니다.".to_string();
                        if !equity_hold_alerted {
                            push_event(
                                &mut updated.events,
                                new_event(
                                    "risk",
                                    "critical",
                                    Some(&row.code),
                                    Some(&row.name),
                                    note.clone(),
                                    updated.config.dry_run,
                                    None,
                                ).alert("risk_trip"),
                            );
                        }
                        equity_hold_alerted = true;
                        equity_gate_note = Some(note);
                    }
                }
                let config_stock = lookup_watch_stock(&updated.config.stocks, &stock_code);
                // User-entered wall-clock limits always use the same selected
                // session context as graph triggers and session aggregates.
                let selected_market_minutes = session_context.local_minutes()?;
                let policy = &strategy_runtime.risk().policy;
                let entry_window_open = policy.entry_open(selected_market_minutes);
                let force_exit_due = policy
                    .force_exit
                    .is_some_and(|force| selected_market_minutes >= force);
                let episode_base_qty = row
                    .graph_state
                    .get("first_entry_qty")
                    .and_then(|value| value.as_f64())
                    .filter(|value| value.is_finite() && *value >= 1.0)
                    .map(|value| value as u64);
                let strategy_base_total = if normalize_position_limit_basis(&updated.config.position_limit_basis) == "purchase" {
                    strategy_purchase_total
                } else {
                    strategy_market_total
                };
                let strategy_committed_amount =
                    strategy_base_total.saturating_add(cycle_committed_buys);
                let policy_sizing = sizing.clone().map(|mut sizing| {
                    if updated.config.dry_run {
                        sizing.total_basis_amount = updated.performance.cash_balance.saturating_add(strategy_market_total);
                    } else if let Some(equity) = risk_equity { sizing.total_basis_amount = equity; }
                    sizing
                });
                // R5a: YAML `atr_risk` sizes the base quantity only while the job omits its own
                // sizing. Any shortfall blocks the BUY below — it never falls back to a fixed size.
                let atr_sizing: Option<Result<u64, String>> = match (
                    super::effective_policy::sizing_request_state(&updated.config),
                    strategy_runtime.position_sizing(),
                ) {
                    (
                        Ok(super::effective_policy::SizingRequestState::Omitted),
                        Some(crate::graph_runtime::model::PositionSizingRule::AtrRisk {
                            value_pct, atr_period, atr_multiplier,
                        }),
                    ) => {
                        let atr_equity = if updated.config.dry_run {
                            Some(updated.performance.cash_balance.saturating_add(strategy_market_total))
                        } else {
                            // N4: 실전은 총자산(risk_equity)만 쓴다 — 매입 기준 합계로 대체하지 않는다.
                            risk_equity
                        };
                        Some(match atr_equity {
                            Some(equity) => super::portfolio_risk::atr_risk_quantity(
                                closed_signal_candles, equity, value_pct,
                                atr_period, atr_multiplier, money,
                            ),
                            None => Err("ATR 위험 사이징: 계좌 총자산을 확인할 수 없어 신규 진입을 차단합니다".to_string()),
                        })
                    }
                    _ => None,
                };
                let atr_stop_quantity = match (
                    super::effective_policy::sizing_request_state(&updated.config),
                    strategy_runtime.position_sizing(),
                ) {
                    (
                        Ok(super::effective_policy::SizingRequestState::Committed),
                        _,
                    ) if updated.config.buy_sizing_basis.as_deref()
                        == Some("risk_per_trade_pct")
                        && updated.config.risk_stop_loss_pct.is_none() =>
                    {
                        match (
                            strategy_runtime.risk().stop_loss_atr,
                            policy_sizing.as_ref(),
                        ) {
                            (Some(rule), Some(sizing)) => {
                                Some(super::effective_policy::atr_stop_risk_quantity(
                                    closed_signal_candles,
                                    sizing.total_basis_amount,
                                    updated.config.buy_sizing_value.unwrap_or_default(),
                                    rule,
                                    money,
                                ))
                            }
                            _ => None,
                        }
                    }
                    (
                        Ok(super::effective_policy::SizingRequestState::Omitted),
                        Some(crate::graph_runtime::model::PositionSizingRule::RiskPct(pct)),
                    ) => match (
                        strategy_runtime.risk().stop_loss_atr,
                        policy_sizing.as_ref(),
                    ) {
                        (Some(rule), Some(sizing)) => {
                            Some(super::effective_policy::atr_stop_risk_quantity(
                                closed_signal_candles,
                                sizing.total_basis_amount,
                                pct,
                                rule,
                                money,
                            ))
                        }
                        _ => None,
                    },
                    _ => None,
                };
                let order_config = policy_sizing.as_ref().map(|sizing|
                    super::effective_policy::order_config(
                        &updated.config, &strategy_runtime, sizing, money,
                        atr_sizing.as_ref().and_then(|r| r.as_ref().ok().copied()),
                        atr_stop_quantity,
                    )
                ).unwrap_or_else(|| updated.config.clone());
                let base_order_decision = desired_order_for_signal(
                    &order_config, config_stock, &signal.action, decision_holding_qty,
                    pending_qty, sizing.as_ref(), graph_order_size, episode_base_qty,
                    graph_position_adjustment, strategy_committed_amount, money,
                );
                let base_order_decision = match (base_order_decision, &atr_sizing) {
                    (
                        OrderDecision::Ready { side: Side::Buy, signal_label, .. }
                        | OrderDecision::Blocked { signal_label: signal_label @ "BUY", .. },
                        Some(Err(reason)),
                    ) => {
                        OrderDecision::Blocked { signal_label, message: reason.clone() }
                    }
                    (other, _) => other,
                };
                let mut signal_key = signal_dedup_key(
                    action_label(&signal.action),
                    candle_ts,
                    force_exit_due,
                    decision_holding_qty,
                );
                // D2: job-level absolute protective stop/target (e.g. from a 2999
                // report's stop_loss/price_target). A hard risk exit like force-exit —
                // fires whenever held and breached, independent of the strategy signal.
                let symbol_fundamentals = working_set_fundamentals
                    .get(&normalized_code)
                    .cloned()
                    .unwrap_or_default();
                let long_horizon = if protection_only {
                    super::long_horizon::LongHorizonDecision::Disabled
                } else {
                    super::long_horizon::evaluate(
                        &updated.config.risk_policy,
                        market_price,
                        &symbol_fundamentals,
                        Utc::now()
                            .with_timezone(&crate::util::kst_offset())
                            .date_naive(),
                    )
                };
                let long_horizon_exit = match &long_horizon {
                    super::long_horizon::LongHorizonDecision::Exit(reason) => Some(reason.clone()),
                    _ => None,
                };
                if !protection_only {
                    match &long_horizon {
                        super::long_horizon::LongHorizonDecision::Disabled => {
                            row.long_horizon_status = None;
                            row.long_horizon_evidence = None;
                        }
                        super::long_horizon::LongHorizonDecision::Hold(evidence) => {
                            row.long_horizon_status = Some("hold".to_string());
                            row.long_horizon_evidence = Some(evidence.clone());
                        }
                        super::long_horizon::LongHorizonDecision::Exit(evidence) => {
                            row.long_horizon_status = Some("exit".to_string());
                            row.long_horizon_evidence = Some(evidence.clone());
                        }
                        super::long_horizon::LongHorizonDecision::EvidenceUnavailable(evidence) => {
                            row.long_horizon_status = Some("evidence_unavailable".to_string());
                            row.long_horizon_evidence = Some(evidence.clone());
                        }
                    }
                }
                if protection_only && !(force_exit_due || protective_reason.is_some() || row.protect.latched) {
                    continue;
                }
                if protection_only {
                    protection_attempted.insert(normalized_code.clone());
                }
                if row.protect.latched && !(force_exit_due || protective_reason.is_some()) {
                    signal_key = format!("{}:{}", row.protect.latch_reason.map(|r| r.as_str()).unwrap_or("PROTECT_TRAIL"), row.protect.latch_bar_ts.unwrap_or_default());
                }
                let order_decision = protection_order_decision(row, &updated.fills, base_order_decision,
                    &signal.reason, &protect_config, protect_bull, decision_holding_qty, price_is_live,
                    force_exit_due, protective_reason, long_horizon_exit);
                let take_profit_exit = !force_exit_due
                    && matches!(protective_exit, Some((_, super::execution_quality::ProtectiveExitKind::TakeProfit)));
                if let OrderDecision::Ready { side: Side::Sell, signal_label: label @ ("PROTECTIVE_SELL" | "FORCE_SELL"), .. } = &order_decision {
                    signal_key = super::protect_ledger::protective_signal_key(
                        label, take_profit_exit, candle_ts, decision_holding_qty, &updated.fills, &stock_code);
                }
                let order_decision = {
                    match order_decision {
                        OrderDecision::Ready {
                            side: Side::Buy,
                            quantity: _,
                            signal_label,
                            note: _,
                        } if !entry_window_open => OrderDecision::Blocked {
                            signal_label,
                            message: "현재 시각은 신규 진입 허용 구간이 아니어서 BUY를 건너뜁니다."
                                .to_string(),
                        },
                        other => other,
                    }
                };
                let order_decision = match (order_decision, equity_gate_block) {
                    (
                        OrderDecision::Ready { side: Side::Buy, signal_label, .. },
                        Some(reason),
                    ) => {
                        if !equity_hold_alerted {
                            equity_gate_note = Some(reason.to_string());
                        }
                        OrderDecision::Blocked { signal_label, message: reason.to_string() }
                    }
                    // 다른 사유(계좌 미확인으로 인한 수량 계산 불가 등)로 이미 막힌 매수에도
                    // 총자산 미확인 사유를 먼저 밝힌다.
                    (OrderDecision::Blocked { signal_label: "BUY", message }, Some(reason)) => {
                        if !equity_hold_alerted {
                            equity_gate_note = Some(reason.to_string());
                        }
                        OrderDecision::Blocked {
                            signal_label: "BUY",
                            message: if message.contains(reason) { message } else { format!("{reason} ({message})") },
                        }
                    }
                    (other, _) => other,
                };
                // ROAD-RISK-1: close-to-close realised-volatility targeting is a
                // deterministic quantity transform after the ordinary risk/cash
                // sizing decision. Enabled policies never fall back when the series
                // is insufficient or has zero variance.
                let order_decision = match order_decision {
                    OrderDecision::Ready {
                        side: Side::Buy,
                        quantity,
                        signal_label,
                        note,
                    } if merged_risk.volatility_target_annual_pct.is_some() => {
                        match super::portfolio_risk::volatility_target_quantity(
                            closed_signal_candles,
                            quantity,
                            &updated.config.signal_timeframe,
                            merged_risk.volatility_target_annual_pct.unwrap_or_default(),
                            merged_risk.volatility_lookback_bars.unwrap_or(20) as usize,
                            merged_risk.volatility_max_scale.unwrap_or(1.0),
                            // US stock minute bars follow the 960-minute chronological line
                            // (1,440 minutes with the D528 `daytime` selection).
                            super::history::input_coordinate(
                                &state.data_root, &stock_code, "self",
                                &updated.config.signal_timeframe, candle_session,
                            ).map_or(super::portfolio_risk::MinuteSessionSpan::Regular,
                                |key| super::portfolio_risk::MinuteSessionSpan::of(&key)),
                        ) {
                            Ok(decision) => {
                                let volatility_note = format!(
                                    "실현변동성 {:.2}% / 목표 {:.2}% / 배수 {:.3}",
                                    decision.realised_annual_pct,
                                    merged_risk.volatility_target_annual_pct.unwrap_or_default(),
                                    decision.scale
                                );
                                OrderDecision::Ready {
                                    side: Side::Buy,
                                    quantity: decision.quantity,
                                    signal_label,
                                    note: Some(match note {
                                        Some(existing) => format!("{existing} / {volatility_note}"),
                                        None => volatility_note,
                                    }),
                                }
                            }
                            Err(message) => OrderDecision::Blocked {
                                signal_label,
                                message,
                            },
                        }
                    }
                    other => other,
                };
                // SPL-S8-F1: cap after the last quantity-increasing transform.
                let order_decision = if let Some(sizing) = policy_sizing.as_ref() {
                    super::effective_policy::cap_order(order_decision, &strategy_runtime, sizing)
                } else { order_decision };
                let order_decision = protection_order_gate(order_decision, &updated, row, daily_buy_limit, &today);
                // ROAD-LOOP-1: research confidence is a final, reduction-only
                // transform after ordinary and realised-volatility sizing.  It
                // cannot increase an order or bypass any downstream risk gate.
                let order_decision = match order_decision {
                    OrderDecision::Ready {
                        side: Side::Buy,
                        quantity,
                        signal_label,
                        note,
                    } if updated
                        .config
                        .risk_policy
                        .research_sizing_multiplier
                        .is_some() =>
                    {
                        let policy = &updated.config.risk_policy;
                        let multiplier = policy.research_sizing_multiplier.unwrap_or_default();
                        match super::portfolio_risk::research_confidence_quantity(
                            quantity, multiplier,
                        ) {
                            Err(message) => OrderDecision::Blocked {
                                signal_label,
                                message,
                            },
                            Ok(adjusted) => {
                                let research_note = format!(
                                    "리서치 신뢰도 {}({}) · 수량 배수 {:.2}",
                                    match policy.research_confidence.as_deref() {
                                        Some("high") => "높음",
                                        Some("medium") => "보통",
                                        Some("low") => "낮음",
                                        _ => "미확인",
                                    },
                                    match policy.research_confidence_source.as_deref() {
                                        Some("model") => "모델 판정",
                                        Some("derived_from_rating") => "평가 등급 환산",
                                        _ => "출처 미확인",
                                    },
                                    multiplier
                                );
                                OrderDecision::Ready {
                                    side: Side::Buy,
                                    quantity: adjusted,
                                    signal_label,
                                    note: Some(match note {
                                        Some(existing) => format!("{existing} / {research_note}"),
                                        None => research_note,
                                    }),
                                }
                            }
                        }
                    }
                    other => other,
                };
                // ROAD-ALPHA-1: regime admission is another reduction-only sizing
                // layer. Its persisted hysteresis state/evidence survives restarts;
                // missing evidence fails closed and SELL remains untouched.
                let order_decision = match order_decision {
                    OrderDecision::Ready {
                        side: Side::Buy,
                        quantity,
                        signal_label,
                        note,
                    } if updated.config.risk_policy.regime_source.is_some() => {
                        match super::regime_policy::regime_quantity(
                            row,
                            &updated.config.risk_policy,
                            &updated.config.signal_timeframe,
                            candle_ts,
                            quantity,
                        ) {
                            Ok((adjusted, weight, active)) => {
                                OrderDecision::Ready {
                                    side: Side::Buy,
                                    quantity: adjusted,
                                    signal_label,
                                    note: Some(match note {
                                        Some(existing) => {
                                            format!(
                                                "{existing} / 시장 국면 {} · 비중 {weight:.2}",
                                                if active { "상승" } else { "하락" }
                                            )
                                        }
                                        None => format!(
                                            "시장 국면 {} · 비중 {weight:.2}",
                                            if active { "상승" } else { "하락" }
                                        ),
                                    }),
                                }
                            }
                            Err(message) => OrderDecision::Blocked {
                                signal_label,
                                message,
                            },
                        }
                    }
                    other => other,
                };
                // A tripped portfolio circuit halts new entries: convert any BUY into
                // a Blocked decision (reusing the standard blocked-attempt logging).
                // Sells/force-exits pass through untouched so risk can still be cut.
                let order_decision = match order_decision {
                    OrderDecision::Ready {
                        side: Side::Buy,
                        signal_label,
                        ..
                    } if portfolio_gate.is_blocked() => {
                        let message = match &portfolio_gate {
                            super::portfolio_risk::PortfolioRiskGate::BlockNewEntries {
                                message,
                                ..
                            } => message.clone(),
                            _ => {
                                "포트폴리오 리스크 서킷으로 신규 진입이 중단되었습니다.".to_string()
                            }
                        };
                        OrderDecision::Blocked {
                            signal_label,
                            message,
                        }
                    }
                    other => other,
                };
                // ROAD-RISK-4: persisted daily-entry and rolling rejection breakers.
                // Like all portfolio gates this only rewrites BUY; SELL remains open.
                let order_decision = match order_decision {
                    OrderDecision::Ready {
                        side: Side::Buy,
                        signal_label,
                        ..
                    } if activity_block_reason.is_some() => OrderDecision::Blocked {
                        signal_label,
                        message: activity_block_reason.clone().unwrap_or_default(),
                    },
                    other => other,
                };
                // ROAD-RISK-2/3: exact account/currency exposure and classification
                // limits. Candidate value is reserved only after every gate passes,
                // so later symbols in the same cycle see earlier queued BUYs.
                let order_decision = match order_decision {
                    OrderDecision::Ready {
                        side: Side::Buy,
                        quantity,
                        signal_label,
                        note,
                    } => (|| {
                        let Some(sizing) = sizing.as_ref() else {
                            return OrderDecision::Blocked { signal_label, message: "계좌 미확인".into() };
                        };
                        let candidate_amount = quantity.saturating_mul(sizing.estimated_unit_amount);
                        match super::portfolio_risk::exposure_block_reason(
                            &updated.config.risk_policy,
                            &risk_usage,
                            &normalized_code,
                            candidate_amount,
                        ) {
                            Some(message) => OrderDecision::Blocked {
                                signal_label,
                                message,
                            },
                            None => OrderDecision::Ready {
                                side: Side::Buy,
                                quantity,
                                signal_label,
                                note,
                            },
                        }
                    })(),
                    other => other,
                };
                // Held history uses the same cache health gate, including additional entry.
                let order_decision = match order_decision {
                    OrderDecision::Ready {
                        side: Side::Buy,
                        quantity,
                        signal_label,
                        note,
                    } if updated.config.risk_policy.max_pair_correlation.is_some() => {
                        let limit = updated
                            .config
                            .risk_policy
                            .max_pair_correlation
                            .unwrap_or_default();
                        let lookback = updated
                            .config
                            .risk_policy
                            .correlation_lookback_bars
                            .unwrap_or(60) as usize;
                        let mut highest = None::<f64>;
                        let mut failure = None::<String>;
                        for held_symbol in risk_usage.symbol_exposure.keys() {
                            if held_symbol.eq_ignore_ascii_case(&normalized_code) {
                                continue;
                            }
                            let held = match super::history::healthy_candles_with_timing(
                                &state,
                                held_symbol,
                                "self",
                                &updated.config.signal_timeframe,
                                candle_session,
                                candle_now,
                                lookback + 1,
                                Some(history_deadline),
                                updated.config.us_daily_signal_timing,
                            )
                            .await
                            {
                                Ok(held) => held,
                                Err(message) => {
                                    failure = Some(message);
                                    break;
                                }
                            };
                            if decision_holding_qty > 0 {
                                continue;
                            }
                            match super::portfolio_risk::aligned_return_correlation(
                                &candles[..closed_count],
                                &held,
                                lookback,
                            ) {
                                Ok(value) => {
                                    highest =
                                        Some(highest.map_or(value, |current| current.max(value)));
                                    if value > limit {
                                        failure = Some(format!(
                                        "보유종목 {held_symbol}와의 상관 {:.3}이 한도 {:.3}을 넘습니다.",
                                        value, limit
                                    ));
                                        break;
                                    }
                                }
                                Err(err) => {
                                    failure = Some(format!(
                                        "보유종목 {held_symbol} 상관 산출 실패: {err}"
                                    ));
                                    break;
                                }
                            }
                        }
                        if let Some(value) = highest {
                            risk_usage.max_observed_correlation = Some(
                                risk_usage
                                    .max_observed_correlation
                                    .map_or(value, |current| current.max(value)),
                            );
                        }
                        match failure {
                            Some(message) => OrderDecision::Blocked {
                                signal_label,
                                message,
                            },
                            None => OrderDecision::Ready {
                                side: Side::Buy,
                                quantity,
                                signal_label,
                                note,
                            },
                        }
                    }
                    other => other,
                };
                let block_reason = entry_halts
                    .read(&updated.config, money, &order_decision, &normalized_code)
                    .await
                    .and_then(|snapshot| candidate_entry_halt_block_reason(
                        snapshot,
                        &updated.config,
                        &Side::Buy,
                        &normalized_code,
                        listings.get(&stock_code).copied(),
                        Utc::now(),
                    ));
                let order_decision = match (order_decision, block_reason) {
                    (OrderDecision::Ready { signal_label, .. }, Some(message)) => OrderDecision::Blocked {
                        signal_label,
                        message: message.to_string(),
                    },
                    (decision, _) => decision,
                };
                // A3: block opening a NEW symbol once the concurrent-position cap is
                // hit (adds to an existing position pass through).
                let order_decision = match order_decision {
                    OrderDecision::Ready {
                        side: Side::Buy,
                        signal_label,
                        ..
                    } if decision_holding_qty == 0
                        && !super::portfolio_risk::position_count_allows_new_entry(
                            initial_open_positions,
                            new_symbols_opened_this_cycle,
                            true,
                            max_concurrent_positions,
                        ) =>
                    {
                        OrderDecision::Blocked {
                            signal_label,
                            message: format!(
                                "동시 보유 종목 한도({})에 도달해 신규 종목 진입을 건너뜁니다.",
                                max_concurrent_positions.unwrap_or_default()
                            ),
                        }
                    }
                    other => other,
                };
                // L4: outside the rebalance window, block new entries (exits pass).
                let order_decision = match order_decision {
                    OrderDecision::Ready {
                        side: Side::Buy,
                        signal_label,
                        ..
                    } if !rebalance_allows_entry => OrderDecision::Blocked {
                        signal_label,
                        message: "리밸런싱 주기가 아니어서 신규 진입을 건너뜁니다.".to_string(),
                    },
                    other => other,
                };
                // Protected symbols absent from the current master survive through
                // the durable ownership descriptor. That permits an exact owned
                // SELL, but never establishes provenance for a new BUY.
                let order_decision = match order_decision {
                OrderDecision::Ready {
                    side: Side::Buy,
                    signal_label,
                    ..
                } if orphan_recovered_codes.contains(&normalized_code) => {
                    OrderDecision::Blocked {
                        signal_label,
                        message: "명시 감시 목록 밖에서 소유권 보호를 위해 복구한 종목은 기존 포지션 SELL만 평가하며 신규 BUY에는 사용하지 않습니다."
                            .to_string(),
                    }
                }
                other => other,
            };
                // ROAD-EXEC-1: ambiguous legacy ownership fails closed until an
                // operator explicitly admits each symbol. A broker account total
                // is never adopted as this job's position.
                let order_decision = match order_decision {
                OrderDecision::Ready { signal_label, .. }
                    if !updated.config.dry_run && !ownership::ownership_ready(&updated) =>
                {
                    OrderDecision::Blocked {
                        signal_label,
                        message: "과거 체결 기록만으로 작업 소유 수량을 증명할 수 없어 주문을 차단했습니다. 작업 소유권 승인이 필요합니다."
                            .to_string(),
                    }
                }
                other => other,
            };
                // V1a ownership boundary: any positive position or active intent
                // with unknown/mismatched provider/profile/account scope blocks
                // both BUY and SELL. Broker holdings may only reduce a proven SELL.
                let order_decision = match order_decision {
                    OrderDecision::Ready { signal_label, .. }
                        if !updated.config.dry_run && scope_block_reason.is_some() =>
                    {
                        OrderDecision::Blocked {
                            signal_label,
                            message: scope_block_reason.clone().unwrap_or_default(),
                        }
                    }
                    other => other,
                };
                // Every SELL path passes this ceiling. The requested quantity
                // starts from job ownership; broker actual/available can only
                // reduce it and cannot add manual or another job's shares.
                let order_decision = apply_sell_quantity_ceiling(
                    order_decision,
                    updated.config.dry_run,
                    decision_holding_qty,
                    holdings_map.get(&normalized_code),
                );
                if maybe_clear_retryable_block_state(
                    row,
                    &order_decision,
                    updated.performance.cash_balance,
                    money.to_ledger(market_price),
                    &execution_settings.costs.for_stock(&stock_code, None),
                    updated.config.dry_run,
                ) {
                    if let Some(message) = row.last_order_message.clone() {
                        push_event(
                            &mut updated.events,
                            new_event(
                                "risk",
                                "info",
                                Some(&row.code),
                                Some(&row.name),
                                message,
                                updated.config.dry_run,
                                None,
                            ),
                        );
                    }
                }
                if kill_switch {
                    push_event(
                        &mut updated.events,
                        new_event(
                            "cycle",
                            "warning",
                            Some(&row.code),
                            Some(&row.name),
                            "전체 주문 중지 · 신호만 확인".to_string(),
                            updated.config.dry_run,
                            None,
                        ),
                    );
                    continue;
                }
                if !row.protect.latched && should_skip_duplicate_signal(
                    row.last_processed_signal_key.as_deref(),
                    &signal_key,
                ) && !super::execution_policy::has_remaining_plan(
                    &updated.execution_plans,
                    &signal_key,
                ) {
                    continue;
                }
                let hard_protective_exit = match &order_decision {
                    OrderDecision::Ready { side, signal_label, .. } => super::protect_ledger::is_hard_protective_exit(
                        *side, row.protect.latched, signal_label, &signal.reason, take_profit_exit),
                    _ => false,
                };
                if let Some(last_attempt) = row.last_attempt_at.as_deref() {
                    if !row.protect.latched && !hard_protective_exit
                        && is_within_cooldown(last_attempt, updated.config.cooldown_seconds) {
                        continue;
                    }
                }

                let order_decision = match order_decision {
                    OrderDecision::Ready { side: Side::Buy, quantity, signal_label, note } => (|| {
                        let Some(sizing) = sizing.as_ref() else {
                            return OrderDecision::Blocked { signal_label, message: "계좌 미확인".into() };
                        };
                        // Reserve portfolio exposure only after every later skip
                        // condition (kill switch, signal de-duplication, cooldown)
                        // has passed. Reserving before those checks would make a
                        // skipped candidate consume another candidate's risk budget.
                        super::portfolio_risk::reserve_candidate_exposure(
                            &updated.config.risk_policy,
                            &mut risk_usage,
                            &normalized_code,
                            quantity.saturating_mul(sizing.estimated_unit_amount),
                        );
                        updated.runtime.risk_usage = risk_usage.clone();
                        cycle_committed_buys = cycle_committed_buys.saturating_add(
                            quantity.saturating_mul(sizing.estimated_unit_amount),
                        );
                        // A3: a buy into a flat symbol opens a new concurrent
                        // position — tally it so later candidates respect the cap.
                        if decision_holding_qty == 0 {
                            new_symbols_opened_this_cycle =
                                new_symbols_opened_this_cycle.saturating_add(1);
                        }
                        OrderDecision::Ready { side: Side::Buy, quantity, signal_label, note }
                    })(),
                    other => other,
                };

                // 이중 안전장치: 파라미터 오류 보호 전용 실행에서는 신규 BUY 주문을 100% 차단한다.
                let order_decision = if param_error_protection_only.is_some() {
                    match order_decision {
                        OrderDecision::Ready { side: Side::Buy, .. } => OrderDecision::None,
                        other => other,
                    }
                } else {
                    order_decision
                };

                match order_decision {
                    OrderDecision::None => {}
                    OrderDecision::Ready {
                        side,
                        quantity,
                        signal_label,
                        note,
                    } => {
                        pending_orders.push(PendingOrderCandidate {
                            candle_inputs: order_candle_inputs.clone(),
                            row_index,
                            stock_code: stock_code.clone(),
                            market_price,
                            signal_key,
                            side,
                            quantity,
                            signal_label,
                            note,
                            holding_ratio_pct: sizing.as_ref().and_then(|s| s.holding_ratio_pct),
                            graph_state_updates: graph_post_fill_state_updates.clone(),
                            price_is_live,
                            is_protective_exit: super::protect_ledger::is_hard_protective_exit(
                                side, row.protect.latched, signal_label, &signal.reason, take_profit_exit),
                        });
                    }
                    OrderDecision::Blocked {
                        signal_label,
                        message,
                    } => {
                        updated.runtime.risk_usage.blocked_reason = Some(message.clone());
                        let reason_code = if signal_label == "BUY" && sizing.is_none() && money.is_us() {
                            "overseas_equity_unconfirmed"
                        } else {
                            "limit_blocked"
                        };
                        record_blocked_attempt(row, signal_label, reason_code, &message);
                        push_event(
                            &mut updated.events,
                            new_event(
                                "risk",
                                "info",
                                Some(&row.code),
                                Some(&row.name),
                                message,
                                updated.config.dry_run,
                                None,
                            ),
                        );
                    }
                }
            }

            pending_orders.sort_by(|left, right| {
                let left_priority = if matches!(left.side, Side::Sell) {
                    0
                } else {
                    1
                };
                let right_priority = if matches!(right.side, Side::Sell) {
                    0
                } else {
                    1
                };
                left_priority
                    .cmp(&right_priority)
                    .then_with(|| match (left.holding_ratio_pct, right.holding_ratio_pct) {
                        (Some(l), Some(r)) => l.partial_cmp(&r).unwrap_or(Ordering::Equal),
                        (Some(_), None) => Ordering::Less,
                        (None, Some(_)) => Ordering::Greater,
                        (None, None) => Ordering::Equal,
                    })
                    .then_with(|| left.row_index.cmp(&right.row_index))
            });

            let mut planned_cash_balance = if updated.config.dry_run {
                Some(updated.performance.cash_balance)
            } else {
                balance_summary.as_ref().and_then(|summary|
                    super::sizing::available_buy_cash(&updated.config, summary, money))
            };
            // R5a: pre-deduct the reserve once, so later buys in this cycle never breach it.
            // Unknown equity/cash with a reserve configured blocks BUYs (sells stay allowed).
            planned_cash_balance = match (planned_cash_balance, reserve_pct, risk_equity) {
                (Some(cash), Some(pct), Some(equity)) => Some(
                    super::portfolio_risk::spendable_cash_with_reserve(cash, equity, Some(pct)),
                ),
                (_, Some(_), _) => None,
                (cash, None, _) => cash,
            };
            let mut remaining_buy_candidates = pending_orders
                .iter()
                .filter(|candidate| matches!(candidate.side, Side::Buy))
                .count() as u64;

            for candidate in pending_orders {
                // Candidates were collected before submission. A previous
                // response in this same cycle may have become unknown; use
                // the existing durable-intent gate before any next mutation.
                if !updated.config.dry_run && has_job_wide_unresolved_order(&updated) {
                    break;
                }
                let today = super::portfolio_risk::market_date_key(Utc::now().timestamp(), money);
                let row = &mut next_rows[candidate.row_index];
                if stop_blocked.contains(&row.code.to_uppercase()) {
                    continue;
                }
                if matches!(candidate.signal_label, "PROTECTIVE_SELL" | "FORCE_SELL" | "PROTECT_TRAIL" | "PROTECT_PROFIT")
                    && !price_map
                        .get(&candidate.stock_code.to_uppercase())
                        .is_some_and(gateway_price_is_fresh)
                {
                    super::freshness::observe_protection(
                        row,
                        &updated.config,
                        price_map.get(&candidate.stock_code.to_uppercase()),
                        Utc::now(),
                        &mut updated.events,
                        &mut protection_alerts,
                    );
                    record_blocked_attempt(
                        row,
                        candidate.signal_label,
                        "protective_price_unavailable",
                        "보호 주문 준비 중 시세가 만료되어 기존 보호 주문을 유지합니다.",
                    );
                    continue;
                }
                let mut quantity = candidate.quantity;
                let mut note = candidate.note.clone();
                let candidate_costs = execution_settings.costs.for_stock(&candidate.stock_code, None);
                if matches!(candidate.side, Side::Buy) {
                    // AU-W-COST: an unknown commission or sell charge is never
                    // assumed 0. New buys wait; sells and exits continue.
                    if !candidate_costs.buy_allowed() {
                        record_blocked_attempt(row, candidate.signal_label, "cost_unconfirmed", execution_settings.costs.hold_reason(&candidate.stock_code));
                        remaining_buy_candidates = remaining_buy_candidates.saturating_sub(1);
                        continue;
                    }
                    let Some(cash) = planned_cash_balance else {
                        let message = if reserve_unconfirmed {
                            "현금 유보 기준(총자산·주문가능현금)을 확인할 수 없어 BUY를 차단합니다."
                        } else {
                            "계좌 미확인"
                        };
                        record_blocked_attempt(row, candidate.signal_label, "account_unconfirmed", message);
                        continue;
                    };
                    let distributable_cash = if remaining_buy_candidates <= 1 {
                        cash
                    } else {
                        cash / remaining_buy_candidates
                    };
                    let affordable_quantity = affordable_quantity_for_cash(
                        distributable_cash,
                        money.to_ledger(candidate.market_price),
                        &candidate_costs,
                    );
                    if affordable_quantity == 0 {
                        let message = if cash_reserve.is_some_and(|reserve| reserve > 0) {
                            "현금 유보 비율을 지키고 남은 현금이 부족해 이번 BUY를 건너뜁니다."
                        } else if updated.config.dry_run {
                            "가상 현금 분배 한도가 부족해 이번 BUY 진입을 건너뜁니다."
                        } else {
                            "예상 가용 현금 분배 한도가 부족해 이번 BUY 주문을 건너뜁니다."
                        };
                        record_blocked_attempt(
                            row,
                            candidate.signal_label,
                            "cash_blocked",
                            message,
                        );
                        push_event(
                            &mut updated.events,
                            new_event(
                                "risk",
                                "info",
                                Some(&row.code),
                                Some(&row.name),
                                message.to_string(),
                                updated.config.dry_run,
                                None,
                            ),
                        );
                        remaining_buy_candidates = remaining_buy_candidates.saturating_sub(1);
                        continue;
                    }
                    let adjusted_quantity = quantity.min(affordable_quantity.max(1));
                    if adjusted_quantity < quantity {
                        let distribution_note = format!(
                            "동순위 현금 분배 기준으로 {}주에서 {}주로 조정",
                            quantity, adjusted_quantity
                        );
                        note = Some(match note {
                            Some(existing) => format!("{existing} / {distribution_note}"),
                            None => distribution_note,
                        });
                    }
                    quantity = adjusted_quantity;
                }

                if matches!(candidate.side, Side::Buy) {
                    if let Some(reason) = super::protect_ledger::buy_block(row, updated.runtime.buy_halt.as_ref(), daily_buy_limit, &today) {
                        record_blocked_attempt(row, candidate.signal_label, "buy_halted", &reason);
                        continue;
                    }
                }
                // Freeze the evaluated candle expiry before any broker venue
                // lookup. Every later wait and every child uses the same bound.
                let candle_inputs = if protection_only {
                    let readiness = if primary_minute_grid.is_some() {
                        if let Some(view) = minute_views.get(&candidate.stock_code) { view.clone() } else {
                            let view = minute_for(&candidate.stock_code, history_deadline).await;
                            minute_views.insert(candidate.stock_code.clone(), view.clone());
                            view
                        }
                    } else { Ok(None) };
                    super::order_candle_guard::protection_inputs(
                        &state, &candidate.stock_code, &updated.config.signal_timeframe,
                        candle_session, feed_batch.get(&candidate.stock_code),
                        readiness,
                        updated.config.us_daily_signal_timing,
                    ).await
                } else {
                    candidate.candle_inputs.clone()
                };
                let input_check = candle_inputs.valid_until(
                    &state.data_root, &candidate.stock_code, candle_session,
                    super::order_candle_guard::now(),
                );
                if let Err(reason) = input_check.clone() {
                    // A blocked attempt must not start the cooldown clock.
                    let previous_attempt = row.last_attempt_at.clone();
                    record_blocked_attempt(row, candidate.signal_label, "stale_candles", &reason);
                    row.last_attempt_at = previous_attempt;
                    push_event(&mut updated.events, new_event("risk", "warning",
                        Some(&row.code), Some(&row.name), reason, updated.config.dry_run, None));
                    if matches!(candidate.side, Side::Buy) {
                        remaining_buy_candidates = remaining_buy_candidates.saturating_sub(1);
                    }
                    continue;
                }
                if updated.config.dry_run {
                    row.last_attempt_at = Some(now_rfc3339());
                    let before_qty = row.strategy_qty.unwrap_or_default();
                    let before_cost = row.strategy_cost_amount.unwrap_or_default();
                    let before_market = row.strategy_market_value.unwrap_or_default();
                    let mut fill = apply_strategy_fill_to_row(
                        row,
                        candidate.side,
                        quantity,
                        candidate.market_price,
                        money,
                        &candidate_costs,
                        true,
                        None,
                        note.clone(),
                        candidate.graph_state_updates.clone(),
                    );
                    updated.performance.cash_balance =
                        apply_cash_delta(updated.performance.cash_balance, fill.cash_delta);
                    row.last_order_action = Some(candidate.signal_label.to_string());
                    row.last_order_status = Some("simulated_fill".to_string());
                    row.last_order_message = Some(match note.as_deref() {
                        Some(note) => {
                            format!(
                                "가상 체결: {} {}주 ({})",
                                candidate.signal_label, quantity, note
                            )
                        }
                        None => format!("가상 체결: {} {}주", candidate.signal_label, quantity),
                    });
                    row.last_order_at = Some(now_rfc3339());
                    row.last_processed_signal_key = Some(candidate.signal_key.clone());
                    updated.runtime.total_dry_runs += 1;
                    super::portfolio_risk::push_order_attempt(
                        &mut updated.runtime.order_attempts,
                        if matches!(candidate.side, Side::Buy) {
                            "BUY"
                        } else {
                            "SELL"
                        },
                        "simulated",
                    );
                    updated.runtime.last_order_at = row.last_order_at.clone();
                    if protect_config.enabled() {
                        if before_qty == 0 && matches!(candidate.side, Side::Buy) {
                            row.protect.cursor_ts = candidate.signal_key.rsplit(':').next().and_then(|ts| ts.parse::<i64>().ok()).or(row.protect.cursor_ts);
                        }
                        super::protect_ledger::on_fill(row, candidate.side, before_qty, money.to_display(fill.fill.price));
                    }
                    super::protect_ledger::reserve(&mut fill.fill, money);
                    let fill_price_for_alert = fill.fill.price;
                    push_fill(&mut updated.fills, fill);
                    super::protect_ledger::sync_slots(row, &updated.fills, &today);
                    super::protect_ledger::settle(row, &updated.fills);
                    super::protect_ledger::copy_runtime_projection(&mut updated, row);
                    ownership::compact_fill_history(&mut updated);
                    refresh_strategy_row_metrics(row, candidate.market_price, money);
                    strategy_purchase_total = strategy_purchase_total
                        .saturating_sub(before_cost)
                        .saturating_add(row.strategy_cost_amount.unwrap_or_default());
                    strategy_market_total = strategy_market_total
                        .saturating_sub(before_market)
                        .saturating_add(row.strategy_market_value.unwrap_or_default());
                    planned_cash_balance = Some(
                        updated.performance.cash_balance.saturating_sub(cash_reserve.unwrap_or(0)),
                    );
                    push_event(
                        &mut updated.events,
                        new_event(
                            "order",
                            "info",
                            Some(&row.code),
                            Some(&row.name),
                            match note.as_deref() {
                                Some(note) => {
                                    format!(
                                        "가상 체결 {} {}주 ({})",
                                        candidate.signal_label, quantity, note
                                    )
                                }
                                None => {
                                    format!("가상 체결 {} {}주", candidate.signal_label, quantity)
                                }
                            },
                            true,
                            None,
                        ).alert(if matches!(candidate.signal_label, "PROTECTIVE_SELL" | "FORCE_SELL" | "PROTECT_TRAIL" | "PROTECT_PROFIT") { "protective_exit" } else { "order_filled" }).with_fill(Some(money.to_display(fill_price_for_alert)), Some(quantity as u64)),
                    );
                    expected_revision = self
                        .persist_job_update(
                            &state.data_root,
                            user_id,
                            mode,
                            workspace_kind,
                            expected_revision,
                            &execution_account,
                            updated.clone(),
                        )
                        .await?;
                    if matches!(candidate.side, Side::Buy) {
                        remaining_buy_candidates = remaining_buy_candidates.saturating_sub(1);
                    }
                    continue;
                }

                let Ok(input_until) = input_check else { continue };
                // Read the exact J/NX/UN orderbook axis immediately before each live
                // BUY. A cycle may spend time evaluating many symbols, so a snapshot
                // captured at cycle start would already be stale here. SELL exits do
                // not consume this liquidity gate.
                let mut execution_visible_depth = u64::MAX;
                let mut explicit_domestic_venue = None::<(String, String)>;
                if execution_provider == "ls" && !money.is_us() {
                    match super::gateway::select_gateway_ls_venue(
                        &state.http,
                        &state.gateway_internal_url,
                        user_id,
                        &execution_profile,
                        &candidate.stock_code,
                        if matches!(candidate.side, Side::Buy) {
                            "BUY"
                        } else {
                            "SELL"
                        },
                        &updated.config,
                        execution_settings.costs.venue_fee_bps(&candidate.stock_code),
                        input_until,
                    )
                    .await
                    {
                        Ok(choice) => explicit_domestic_venue = Some(choice),
                        Err(reason) => {
                            record_blocked_attempt(
                                row,
                                candidate.signal_label,
                                "venue_capability",
                                &reason,
                            );
                            push_event(
                                &mut updated.events,
                                new_event(
                                    "risk",
                                    "warning",
                                    Some(&row.code),
                                    Some(&row.name),
                                    reason,
                                    false,
                                    None,
                                ),
                            );
                            continue;
                        }
                    }
                }

                if matches!(candidate.side, Side::Buy) {
                    let now_ts = chrono::Utc::now().timestamp();
                    if execution_capabilities.venue_candidates.len() >= 2
                        && execution_provider != "ls"
                        && updated.config.execution_policy.venue_routing.as_deref()
                            == Some("best_explicit")
                    {
                        let krx = fetch_gateway_orderbook(
                            &state.http,
                            &state.gateway_internal_url,
                            user_id,
                            "prod",
                            &candidate.stock_code,
                            "J",
                        )
                        .await;
                        let nxt = fetch_gateway_orderbook(
                            &state.http,
                            &state.gateway_internal_url,
                            user_id,
                            "prod",
                            &candidate.stock_code,
                            "NX",
                        )
                        .await;
                        let quality_error = match (&krx, &nxt) {
                        (Ok(krx), Ok(nxt)) => [
                            super::execution_quality::entry_orderbook_block_reason(
                                false,
                                true,
                                Some(krx),
                                "krx",
                                quantity,
                                chrono::Utc::now().timestamp_millis(),
                            ),
                            super::execution_quality::entry_orderbook_block_reason(
                                false,
                                true,
                                Some(nxt),
                                "nxt",
                                quantity,
                                chrono::Utc::now().timestamp_millis(),
                            ),
                        ]
                        .into_iter()
                        .flatten()
                        .next(),
                        _ => Some(
                            "KRX·NXT 호가를 모두 확인하지 못해 거래소 지정 주문을 막았습니다."
                                .to_string(),
                        ),
                    };
                        if let Some(reason) = quality_error {
                            record_blocked_attempt(
                                row,
                                candidate.signal_label,
                                "venue_quality",
                                &reason,
                            );
                            push_event(
                                &mut updated.events,
                                new_event(
                                    "risk",
                                    "warning",
                                    Some(&row.code),
                                    Some(&row.name),
                                    reason,
                                    false,
                                    None,
                                ),
                            );
                            remaining_buy_candidates = remaining_buy_candidates.saturating_sub(1);
                            continue;
                        }
                        let (krx, nxt) = (krx.unwrap(), nxt.unwrap());
                        let Some((krx_fee_bps, nxt_fee_bps)) =
                            execution_settings.costs.venue_fee_bps(&candidate.stock_code)
                        else {
                            record_blocked_attempt(row, candidate.signal_label, "cost_unconfirmed", "KRX·NXT 수수료 미확인 · 매수 보류");
                            remaining_buy_candidates = remaining_buy_candidates.saturating_sub(1);
                            continue;
                        };
                        let choice = super::execution_policy::choose_venue(
                            &[(execution_capabilities.venue_candidates[0], &krx, krx_fee_bps),
                              (execution_capabilities.venue_candidates[1], &nxt, nxt_fee_bps)],
                            true,
                        )?;
                        let selected = if choice.0 == "KRX" { &krx } else { &nxt };
                        execution_visible_depth = selected
                            .ask_volumes
                            .iter()
                            .filter(|value| **value > 0)
                            .map(|value| *value as u64)
                            .sum();
                        explicit_domestic_venue = Some(choice);
                    } else {
                        let (orderbook_market, expected_axis) = if money.is_us() {
                            ("", "")
                        } else if let Some((venue, _)) = &explicit_domestic_venue {
                            if venue == "NXT" {
                                ("NX", "nxt")
                            } else {
                                ("J", "krx")
                            }
                        } else {
                            match watch_bot_orderbook_axis_at(
                                &state.data_root,
                                &execution_provider,
                                now_ts,
                            ) {
                                Ok(axis) => axis,
                                Err(reason) => {
                                    record_blocked_attempt(
                                        row,
                                        candidate.signal_label,
                                        "orderbook_session_blocked",
                                        &reason,
                                    );
                                    push_event(
                                        &mut updated.events,
                                        new_event(
                                            "risk",
                                            "warning",
                                            Some(&row.code),
                                            Some(&row.name),
                                            reason,
                                            false,
                                            None,
                                        ),
                                    );
                                    remaining_buy_candidates =
                                        remaining_buy_candidates.saturating_sub(1);
                                    continue;
                                }
                            }
                        };
                        let orderbook = fetch_gateway_orderbook(
                            &state.http,
                            &state.gateway_internal_url,
                            user_id,
                            "prod",
                            &candidate.stock_code,
                            orderbook_market,
                        )
                        .await;
                        let reason = if money.is_us() {
                            super::execution_quality::overseas_entry_orderbook_block_reason(
                                orderbook.as_ref().ok(),
                                quantity,
                                chrono::Utc::now().timestamp_millis(),
                            )
                        } else {
                            match orderbook.as_ref() {
                                Ok(book) => super::execution_quality::entry_orderbook_block_reason(
                                    false,
                                    true,
                                    Some(book),
                                    expected_axis,
                                    quantity,
                                    chrono::Utc::now().timestamp_millis(),
                                ),
                                Err(_) => super::execution_quality::entry_orderbook_block_reason(
                                    false,
                                    true,
                                    None,
                                    expected_axis,
                                    quantity,
                                    chrono::Utc::now().timestamp_millis(),
                                ),
                            }
                        };
                        if let Some(reason) = reason {
                            record_blocked_attempt(
                                row,
                                candidate.signal_label,
                                "orderbook_quality",
                                &reason,
                            );
                            push_event(
                                &mut updated.events,
                                new_event(
                                    "risk",
                                    "warning",
                                    Some(&row.code),
                                    Some(&row.name),
                                    reason,
                                    false,
                                    None,
                                ),
                            );
                            remaining_buy_candidates = remaining_buy_candidates.saturating_sub(1);
                            continue;
                        }
                        if let Ok(book) = orderbook {
                            execution_visible_depth = book
                                .ask_volumes
                                .iter()
                                .filter(|value| **value > 0)
                                .map(|value| *value as u64)
                                .sum();
                        }
                    }
                }

                let action = if matches!(candidate.side, Side::Buy) {
                    "BUY"
                } else {
                    "SELL"
                };
                // O1: 전략이 지정가(DAY, % 오프셋)를 정했으면 일반 진입·청산 신호에만 적용한다.
                // 보호·강제 청산은 전략 주문 유형과 무관하게 작업의 기존 주문 방식 그대로 나간다.
                let (requested_order_type, limit_cap) = super::effective_policy::submission_order_request(
                    strategy_runtime.risk().policy.strategy_limit_cap_pct, candidate.is_protective_exit,
                    candidate.signal_label, updated.config.order_price_type.as_deref(),
                    updated.config.limit_slippage_cap_pct,
                );
                let submission = execution_capabilities.validate_policy(&updated.config.execution_policy)
                    .and_then(|()| super::execution_policy::OrderSubmission::build(
                        execution_capabilities, requested_order_type,
                        candidate.market_price, matches!(candidate.side, Side::Buy),
                        limit_cap,
                    ));
                let submission = match submission {
                    Ok(plan) => plan,
                    Err(reason) => {
                        record_blocked_attempt(row, candidate.signal_label, "order_capability_blocked", &reason);
                        continue;
                    }
                };
                match super::execution_policy::prepare_slice(
                    &mut updated.execution_plans,
                    &updated.config.execution_policy,
                    &candidate.signal_key,
                    &candidate.stock_code,
                    action,
                    quantity,
                    execution_visible_depth,
                    chrono::Utc::now().timestamp(),
                )? {
                    super::execution_policy::SliceGate::Wait => continue,
                    super::execution_policy::SliceGate::Ready(slice_quantity) => {
                        quantity = quantity.min(slice_quantity);
                    }
                }
                if let Some((venue, evidence)) = &explicit_domestic_venue {
                    if let Some(plan) = updated
                        .execution_plans
                        .iter_mut()
                        .find(|plan| plan.signal_key == candidate.signal_key)
                    {
                        plan.selected_venue = Some(venue.clone());
                        plan.venue_evidence = Some(evidence.clone());
                    }
                }
                let limit_price = submission.price;
                let order_is_limit = submission.is_limit();
                // B6: refuse a live limit order priced off a stale fallback quote.
                if let Some(reason) = super::execution_quality::order_quote_block_reason(
                    &updated.config, candidate.price_is_live, order_is_limit,
                ) {
                    record_blocked_attempt(row, candidate.signal_label, "stale_quote", reason);
                    push_event(
                        &mut updated.events,
                        new_event(
                            "risk",
                            "warning",
                            Some(&row.code),
                            Some(&row.name),
                            reason.to_string(),
                            updated.config.dry_run,
                            None,
                        ),
                    );
                    if matches!(candidate.side, Side::Buy) {
                        remaining_buy_candidates = remaining_buy_candidates.saturating_sub(1);
                    }
                    continue;
                }
                if n18_block_candidate(row, candidate.signal_label, !money.is_us(), Utc::now()) {
                    continue;
                }
                // B2 OCO: 우리가 SELL을 내기 전에 잔류 브로커 스톱을 먼저 취소해 수량을 푼다
                // (안 그러면 같은 수량에 우리 매도 + 브로커 스톱이 겹쳐 중복매도/공매도 위험).
                if matches!(candidate.signal_label, "PROTECTIVE_SELL" | "FORCE_SELL" | "PROTECT_TRAIL" | "PROTECT_PROFIT")
                    && !price_map
                        .get(&candidate.stock_code.to_uppercase())
                        .is_some_and(gateway_price_is_fresh)
                {
                    super::freshness::observe_protection(
                        row,
                        &updated.config,
                        price_map.get(&candidate.stock_code.to_uppercase()),
                        Utc::now(),
                        &mut updated.events,
                        &mut protection_alerts,
                    );
                    record_blocked_attempt(
                        row,
                        candidate.signal_label,
                        "protective_price_unavailable",
                        "보호 주문 전송 전에 시세가 만료되어 기존 보호 주문을 유지합니다.",
                    );
                    continue;
                }
                // Resolve all deterministic local routing gates before creating the
                // crash-surviving intent. Only a request that is actually about to
                // cross the process boundary may leave an unresolved intent behind.
                let overseas_stock = if money.is_us() {
                    let stock = lookup_watch_stock(&updated.config.stocks, &candidate.stock_code)
                        .ok_or_else(|| {
                        format!("미장 주문 종목 설정 누락: {}", candidate.stock_code)
                    })?;
                    if let Err(reason) = overseas_order_exchange(stock) {
                        record_blocked_attempt(
                            row,
                            candidate.signal_label,
                            "us_exact_route_missing",
                            &reason,
                        );
                        push_event(
                            &mut updated.events,
                            new_event(
                                "execution",
                                "warning",
                                Some(&row.code),
                                Some(&row.name),
                                reason,
                                false,
                                None,
                            ),
                        );
                        continue;
                    }
                    // A4: 정적 us_session::at 은 조기 폐장을 모른다. 실주문
                    // 전송 직전에 달력 활성 세션과 브로커 주문창을 모두 확인한다
                    // (dry_run 은 위에서 이미 continue 하므로 영향 없음).
                    let selected_session = (matches!(candidate.side, Side::Buy)
                        && crate::candle_time::minute_ncnt(&updated.config.signal_timeframe)
                            .is_some())
                    .then_some(candle_session);
                    if let Err(reason) = super::gateway::overseas_live_order_gate_for_session(
                        &state.data_root,
                        &execution_provider,
                        Utc::now(),
                        selected_session,
                    ) {
                        record_blocked_attempt(
                            row,
                            candidate.signal_label,
                            "us_session_closed",
                            &reason,
                        );
                        push_event(
                            &mut updated.events,
                            new_event(
                                "execution",
                                "warning",
                                Some(&row.code),
                                Some(&row.name),
                                reason,
                                false,
                                None,
                            ),
                        );
                        continue;
                    }
                    Some(stock.clone())
                } else {
                    None
                };
                let kis_domestic_route = if !money.is_us() && execution_provider == "kis" {
                    let now_ts = Utc::now().timestamp();
                    let explicit_venue = explicit_domestic_venue
                        .as_ref()
                        .map(|choice| choice.0.as_str());
                    match resolve_kis_domestic_route_live(
                        &state.data_root,
                        now_ts,
                        order_is_limit,
                        explicit_venue,
                    ) {
                        Ok(route) => Some(route),
                        Err(reason) => {
                            let message = format!("세션 차단: {reason}");
                            record_blocked_attempt(
                                row,
                                candidate.signal_label,
                                "kis_session_blocked",
                                &message,
                            );
                            push_event(
                                &mut updated.events,
                                new_event(
                                    "execution",
                                    "warning",
                                    Some(&row.code),
                                    Some(&row.name),
                                    message,
                                    false,
                                    None,
                                ),
                            );
                            continue;
                        }
                    }
                } else {
                    None
                };
                if let Err(reason) = super::gateway::check_input_until(input_until).and_then(|()| {
                    candle_inputs.check(&state.data_root, &candidate.stock_code, candle_session,
                        super::order_candle_guard::now())
                }) {
                    record_blocked_attempt(row, candidate.signal_label, "stale_candles", &reason);
                    continue;
                }
                // ROAD-LOOP-3: manual live approval is evaluated only after every
                // ordinary sizing/risk/liquidity/session/routing guard above has
                // passed. Approval never enlarges quantity. On the next cycle all
                // guards run again before an approved row can be consumed.
                match super::approval::gate_order(
                    &updated.config,
                    &mut updated.approval_candidates,
                    &candidate.signal_key,
                    &candidate.stock_code,
                    action,
                    quantity,
                    candidate.is_protective_exit,
                ) {
                    super::approval::ApprovalGate::Awaiting => {
                        row.last_order_status = Some("approval_pending".to_string());
                        row.last_order_message = Some(
                            "모든 자동 점검을 통과했고 주문 승인을 기다립니다."
                                .to_string(),
                        );
                        push_event(
                            &mut updated.events,
                            new_event(
                                "approval",
                                "info",
                                Some(&row.code),
                                Some(&row.name),
                                "주문 후보를 승인 큐에 저장했습니다.".to_string(),
                                false,
                                None,
                            ),
                        );
                        continue;
                    }
                    super::approval::ApprovalGate::Rejected => continue,
                    super::approval::ApprovalGate::Approved(approved) => {
                        quantity = quantity.min(approved);
                    }
                    super::approval::ApprovalGate::ApprovedAutoProtective(approved) => {
                        quantity = quantity.min(approved);
                        push_event(
                            &mut updated.events,
                            new_event(
                                "approval",
                                "warning",
                                Some(&row.code),
                                Some(&row.name),
                                format!(
                                    "수동 승인 예외(자동 보호 청산 옵션): {} {}주를 승인 없이 전송합니다.",
                                    candidate.signal_label, quantity
                                ),
                                false,
                                None,
                            ),
                        );
                    }
                }
                // The cooldown clock starts only once the order has passed the
                // stale-candle and approval gates, never for a blocked/awaiting one.
                row.last_attempt_at = Some(now_rfc3339());
                let mut protected_deadline = None;
                if matches!(candidate.side, Side::Sell) && row.broker_stop_order_no.is_some()
                    && row.broker_stop_protection.as_ref().is_none_or(|state| !state.blocks_new_intents())
                {
                    let result = async {
                        super::gateway::check_input_until(input_until)?;
                        stop_cycle.cancel(self, &mut updated, &mut expected_revision, row, (&candidate.signal_key, input_until), false).await?;
                        stop_cycle.recover(self, &mut updated, &mut expected_revision, row, false).await
                    }.await;
                    if let Err(error) = result {
                        broker_stop::record_symbol_failure(row, error)?;
                        stop_blocked.insert(row.code.to_uppercase());
                        continue;
                    }
                    if row.broker_stop_protection.as_ref().is_none_or(|stop| stop.phase != Phase::Ready) {
                        continue;
                    }
                }
                if let Some(stop) = row.broker_stop_protection.as_ref().filter(|stop| stop.blocks_new_intents()) {
                    let soft_stop = matches!(candidate.side, Side::Sell)
                        && !protection_fill_deferred
                        && matches!(candidate.signal_label, "PROTECTIVE_SELL" | "PROTECT_TRAIL" | "PROTECT_PROFIT");
                    let confirmed_fallback = if soft_stop {
                        broker_stop::confirmed_soft_stop_quantity(&updated, row, &order_history, &holdings_map, money)
                    } else {
                        None
                    };
                    if let Some(owned) = confirmed_fallback {
                        quantity = quantity.min(owned);
                    } else {
                        if !matches!(candidate.side, Side::Sell) || stop.phase != Phase::Ready
                            || stop.signal_key != candidate.signal_key
                        {
                            continue;
                        }
                        let Some(cancelled_quantity) = stop.owner_ack.as_ref().and_then(|ack| ack.cancelled_quantity)
                        else { continue; };
                        let owned = super::ownership::owned_quantity_for_symbol(&updated, &row.code, money);
                        quantity = quantity.min(cancelled_quantity).min(owned);
                        if quantity == 0 { continue; }
                        protected_deadline = Some(stop.input_valid_until_utc.min(input_until));
                    }
                }
                if matches!(candidate.side, Side::Sell) && row.broker_stop_order_no.is_some() {
                    continue;
                }
                let mut intent = new_live_order_intent(
                    row,
                    candidate.side,
                    quantity,
                    candidate.market_price,
                    money,
                    &execution_provider,
                    &execution_profile,
                    &execution_account,
                    &candidate.signal_key,
                    submission.order_type(),
                    explicit_domestic_venue
                        .as_ref()
                        .map(|choice| choice.0.as_str()),
                    updated
                        .execution_plans
                        .iter()
                        .find(|plan| plan.signal_key == candidate.signal_key)
                        .and_then(|plan| plan.root_client_intent_id.as_deref()),
                    updated
                        .execution_plans
                        .iter()
                        .find(|plan| plan.signal_key == candidate.signal_key)
                        .map(|plan| plan.replace_count)
                        .unwrap_or_default(),
                    note.clone(),
                    candidate.graph_state_updates.clone(),
                )?;
                super::protect_ledger::reserve(&mut intent.fill, money);
                super::protect_ledger::copy_runtime_projection(&mut updated, row);
                // Persist the latch/cursor and slot in the same pre-send intent boundary.
                let intent_id = intent
                    .fill
                    .client_intent_id
                    .clone()
                    .ok_or_else(|| "주문 식별번호가 없어 주문을 보내지 않았습니다".to_string())?;
                let mut protected_order = None;
                if let Some(deadline) = protected_deadline {
                    let stop = row.broker_stop_protection.as_mut().ok_or("보호 주문 상태 미확인")?;
                    let scope = stop_cycle.gateway.scope(&row.code, &stop.trading_date);
                    let native_route = kis_domestic_route.as_ref();
                    let us_exit_venue = if money.is_us() {
                        lookup_watch_stock(&updated.config.stocks, &row.code)
                            .and_then(|stock| us_stop_venue(stock).ok())
                            .unwrap_or("")
                    } else { "" };
                    let exit_venue = native_route.map(|route| route.2.as_str())
                        .or_else(|| explicit_domestic_venue.as_ref().map(|choice| choice.0.as_str()))
                        .unwrap_or(us_exit_venue);
                    let exit_limit = if order_is_limit && !native_route.is_some_and(|route| route.1) {
                        if money.is_us() {
                            let Some(exact) = super::WatchBotMoney::to_ledger_usd4_exact(limit_price) else {
                                broker_stop::record_symbol_failure(row, "미장 보호 청산 지정가가 소수점 4자리 범위를 벗어났습니다".into())?;
                                stop_blocked.insert(row.code.to_uppercase());
                                continue;
                            };
                            exact
                        } else {
                            limit_price.round().max(1.0) as u64
                        }
                    } else { 0 };
                    let command = serde_json::json!({
                        "operation_id": intent_id, "scope": scope, "symbol": row.code,
                        "trading_date": stop.trading_date, "purpose": "decision_input",
                        "cancel_operation_id": stop.cancel_operation_id, "owner_ack": stop.owner_ack,
                        "input_valid_until_utc": deadline, "quantity": quantity,
                        "side": "SELL", "order_type": submission.order_type(),
                        "limit_price": exit_limit, "venue": exit_venue,
                        "order_division": native_route.map(|route| route.0.as_str()),
                    });
                    if let Err(error) = stop_cycle.register(&command, &intent_id, &scope).await {
                        broker_stop::record_symbol_failure(row, error)?;
                        stop_blocked.insert(row.code.to_uppercase());
                        continue;
                    }
                    protected_order = Some(command);
                    stop.phase = Phase::ExitPending;
                    stop.exit_attempt_id = Some(intent_id.clone());
                    intent.fill.cancel_operation_id = Some(stop.cancel_operation_id.clone());
                }
                expected_revision = self
                    .persist_live_order_intent(
                        &state.data_root,
                        user_id,
                        mode,
                        workspace_kind,
                        job_id,
                        expected_revision,
                        &intent.fill,
                        row,
                    )
                    .await?;
                push_fill(&mut updated.fills, intent);
                super::protect_ledger::sync_slots(row, &updated.fills, &today);
                super::protect_ledger::copy_runtime_projection(&mut updated, row);
                ownership::compact_fill_history(&mut updated);
                let _transport_stage = enter(Stage::OrderTransport);
                let protected_scope = protected_order.as_ref().map(|command| command["scope"].clone());
                let live_order = super::order_candle_guard::send(
                    &state.data_root, &candidate.stock_code, candle_session, &candle_inputs,
                    async {
                    super::gateway::check_input_until(input_until)?;
                    if let Some(command) = protected_order {
                        let deadline = command["input_valid_until_utc"].as_i64().ok_or_else(||
                            crate::n18_order_guard::error_json(&crate::n18_order_guard::input_denial(false)).to_string())?;
                        super::gateway::check_input_until(deadline)?;
                        return stop_cycle.gateway.dispatch("decision_input", command).await;
                    }
                    let gateway_input = super::gateway::GatewayOrderInput { request_id: &intent_id, input_until };
                    use super::execution_policy::OrderAdapter;
                    let target = match execution_capabilities.submit {
                        OrderAdapter::GatewayOverseas => super::gateway::MarketOrderTarget::Overseas {
                            stock: overseas_stock
                                .as_ref()
                                .ok_or_else(|| "미장 주문 사전검증 결과가 없습니다".to_string())?,
                        },
                        OrderAdapter::GatewayDomestic => super::gateway::MarketOrderTarget::Domestic {
                            stock_code: &candidate.stock_code,
                            stock_name: &row.name,
                            order_type: submission.order_type(),
                            price: if order_is_limit {
                                limit_price.round().max(1.0) as u64
                            } else {
                                0
                            },
                            venue: explicit_domestic_venue
                                .as_ref()
                                .map(|choice| choice.0.as_str()),
                            stop_price: 0, // 일반 진입 주문(스톱 아님)
                            config: Some(&updated.config),
                            venue_fee_bps: execution_settings.costs.venue_fee_bps(&candidate.stock_code),
                        },
                        _ => return Err("선택한 증권사 주문 방식을 지원하지 않습니다".to_string()),
                    };
                    let market_ctx = super::gateway::GatewayMarketContext {
                        client: &state.http,
                        gateway_base: &state.gateway_internal_url,
                        user_id,
                        mode: &execution_profile,
                        execution_provider: &execution_provider,
                        execution_profile: &execution_profile,
                        money,
                        stocks: &updated.config.stocks,
                    };
                    super::gateway::submit_gateway_market_order(
                        &state.data_root, &market_ctx, target, action, quantity, submission, gateway_input,
                    )
                    .await
                }).await;
                let live_order = match (&live_order, protected_scope) {
                    (Err(error), Some(scope))
                        if matches!(broker_stop::denial(error).as_deref(), Some("stale_candles" | "order_input_expired")) =>
                    {
                        let proof = crate::n18_order_guard::strict_json(error.as_bytes()).map_err(|e| e.to_string())?;
                        match stop_cycle.gateway.record_exit_no_send(&intent_id, scope, proof).await {
                            Ok(()) => live_order,
                            Err(error) => Err(error),
                        }
                    }
                    _ => live_order,
                };
                let mut us_route: Option<(String, String)> = None;
                let live_order_id = live_order.and_then(|payload| {
                    let order_id = extract_broker_order_id(&payload).ok_or_else(|| {
                        "접수 여부 미확인 · 유효한 주문번호가 없습니다".to_string()
                    })?;
                    us_route = payload["_wts_order_session"]
                        .as_str()
                        .zip(payload["_wts_order_venue"].as_str())
                        .map(|(session, venue)| (session.to_string(), venue.to_string()));
                    Ok((
                        order_id,
                        extract_broker_org_no(&payload),
                        extract_broker_venue(&payload),
                        extract_broker_ord_dvsn(&payload),
                    ))
                });
                drop(_transport_stage);
                match live_order_id {
                    Ok((order_id, broker_org_no, broker_venue, broker_ord_dvsn)) => {
                        let explicit_venue = explicit_domestic_venue
                            .as_ref()
                            .map(|choice| choice.0.as_str())
                            .filter(|venue| matches!(*venue, "KRX" | "NXT" | "SOR"));
                        let persisted_venue = broker_venue.as_deref().or(explicit_venue);
                        expected_revision = self
                            .bind_persisted_live_order_intent(
                                &state.data_root,
                                user_id,
                                mode,
                                workspace_kind,
                                job_id,
                                expected_revision,
                                &intent_id,
                                &order_id,
                                broker_org_no.as_deref(),
                                persisted_venue,
                                broker_ord_dvsn.as_deref(),
                                us_route.as_ref().map(|(session, venue)| (session.as_str(), venue.as_str())),
                            )
                            .await?;
                        if let Some(stop) = row.broker_stop_protection.as_mut().filter(|stop| stop.exit_attempt_id.as_ref() == Some(&intent_id)) {
                            broker_stop::exit_disposition(stop, None, expected_revision);
                            super::protect_ledger::copy_runtime_projection(&mut updated, row);
                        }
                        super::approval::consume_candidate(&mut updated.approval_candidates, &candidate.signal_key);
                        bind_live_order_intent(&mut updated.fills, &intent_id, &order_id)?;
                        if let Some(fill) = updated
                            .fills
                            .iter_mut()
                            .find(|fill| fill.client_intent_id.as_deref() == Some(&intent_id))
                        {
                            fill.broker_org_no = broker_org_no;
                            if let Some(venue) = persisted_venue {
                                fill.venue = Some(venue.to_string());
                            }
                            if let Some((session, venue)) = us_route.take() {
                                fill.order_session = Some(session);
                                fill.venue = Some(venue);
                            }
                            if let Some(dvsn) = broker_ord_dvsn {
                                fill.broker_ord_dvsn = Some(dvsn);
                            }
                        }
                        row.last_order_action = Some(candidate.signal_label.to_string());
                        row.last_order_status = Some("submitted".to_string());
                        row.last_order_message = Some(match note.as_deref() {
                            Some(note) => format!("주문이 자동 접수되었습니다 ({})", note),
                            None => "주문이 자동 접수되었습니다".to_string(),
                        });
                        row.last_order_id = Some(order_id.clone());
                        row.last_order_at = Some(now_rfc3339());
                        super::execution_policy::commit_slice(
                            &mut updated.execution_plans,
                            &candidate.signal_key,
                            quantity,
                            row.last_order_at.as_deref().unwrap_or_default(),
                        );
                        row.last_processed_signal_key = Some(candidate.signal_key);
                        updated.runtime.total_orders += 1;
                        super::portfolio_risk::push_order_attempt(
                            &mut updated.runtime.order_attempts,
                            action,
                            "accepted",
                        );
                        updated.runtime.last_order_at = row.last_order_at.clone();
                        if matches!(candidate.side, Side::Buy) {
                            planned_cash_balance = planned_cash_balance.map(|cash| cash.saturating_sub(
                                effective_buy_unit_amount(
                                    money.to_ledger(candidate.market_price),
                                    &candidate_costs,
                                )
                                .saturating_mul(quantity),
                            ));
                        }
                        // B2 브래킷: 진입(BUY) 접수 뒤 잔류 보호 스톱을 별도 의도로 발주.
                        // 엔진/피드가 죽어도 브로커가 stop_price에서 자동 손절. 실패 시 D2
                        // 소프트스톱이 폴백(이벤트 기록).
                        // 미국 종목의 확인된 거래소(NAS/NYS/AMS)가 없으면 추측하지 않고 스톱을 걸지 않는다.
                        let us_venue = if money.is_us() {
                            lookup_watch_stock(&updated.config.stocks, &candidate.stock_code)
                                .ok_or_else(|| "미국 종목 거래소 미확인".to_string())
                                .and_then(us_stop_venue)
                        } else { Ok("") };
                        if broker_stop_eligible
                            && matches!(candidate.side, Side::Buy)
                            && row.broker_stop_order_no.is_none()
                            && us_venue.is_ok()
                        {
                            let derived = super::model::broker_stop_w3::derive_broker_stop_trigger_with_source(
                                broker_stop_price,
                                broker_stop_risk,
                                row,
                                Some((quantity, candidate.market_price)),
                                candidate.graph_state_updates.get("entry_atr").and_then(serde_json::Value::as_f64),
                            );
                            if let Some((stop, stop_explicit, stop_source)) = derived {
                                let stop_quantity = quantity;
                                // KR: 정수 원(호가 정규화), US: exact USD×10_000 고정소수점. 슬리피지 None/0 이면 지정가 = 트리거.
                                let Some((stop_trigger, stop_limit)) = super::model::broker_stop_w3::broker_stop_ledger_prices(
                                    stop, stop_explicit, updated.config.broker_stop_slippage_pct, money,
                                ) else {
                                    continue;
                                };
                                let stop_venue = if money.is_us() {
                                    us_venue.unwrap_or("")
                                } else if let Some(venue) = broker_stop_spec
                                    .map(|spec| spec.initial_default_venue.as_str())
                                    .filter(|venue| !venue.is_empty() && execution_provider != "kiwoom")
                                {
                                    // kis/kr·toss/kr: 계약의 초기 기본 거래소(KRX). kiwoom/kr 은
                                    // 명시 거래소 우선(빈 값 허용) 규칙을 아래에서 유지한다.
                                    venue
                                } else {
                                    explicit_domestic_venue.as_ref().map_or("", |choice| choice.0.as_str())
                                };
                                let send = super::order_candle_guard::send(
                                    &state.data_root, &candidate.stock_code, candle_session, &candle_inputs,
                                    async {
                                        let at = super::order_candle_guard::now();
                                        super::gateway::check_input_until(input_until)?;
                                        let date = if money.is_us() {
                                            crate::us_session::stop_trading_date_yyyymmdd(&execution_provider, at.timestamp())
                                                .ok_or_else(|| "미국 브로커 영업일 미확인".to_string())?
                                        } else {
                                            at.with_timezone(&chrono_tz::Asia::Seoul).format("%Y%m%d").to_string()
                                        };
                                        let operation = format!("{intent_id}:broker-stop");
                                        let scope = stop_cycle.gateway.scope(&candidate.stock_code, &date);
                                        let command = serde_json::json!({
                                            "operation_id": operation, "scope": scope,
                                            "symbol": candidate.stock_code, "trading_date": date,
                                            "purpose": "decision_input", "side": "SELL", "order_type": "limit",
                                            "input_valid_until_utc": input_until, "venue": stop_venue,
                                            "quantity": stop_quantity, "trigger_price": stop_trigger, "limit_price": stop_limit,
                                        });
                                        place_broker_stop(&stop_cycle, &operation, &scope, command).await
                                    },
                                );
                                let scope = super::broker_stop_intent::Scope {
                                    data_root: &state.data_root, user_id, mode, workspace_kind, job_id,
                                    parent_intent_id: &intent_id,
                                };
                                let (revision, child, placed) = self.submit_broker_stop_child(
                                    &scope, expected_revision, row, stop_quantity, (stop_trigger, stop_limit), stop_venue, send,
                                ).await?;
                                expected_revision = revision;
                                if let Some(parent) = updated.fills.iter_mut().find(|fill| fill.client_intent_id.as_deref() == Some(intent_id.as_str())) {
                                    parent.broker_stop_intent = Some(child.clone());
                                }
                                super::broker_stop_intent::add_accepted_sell_ledger(&mut updated.fills, &intent_id, &child);
                                // Publish the child status in the same row projection as the final cycle.
                                if !updated.stocks.iter().any(|stored| stored.code == row.code) {
                                    updated.stocks.push(row.clone());
                                }
                                super::protect_ledger::copy_runtime_projection(&mut updated, row);
                                if child.unresolved() {
                                    updated.runtime.last_error = child.response.as_ref().map(serde_json::Value::to_string);
                                }
                                match placed {
                                    Ok((ono, org)) => {
                                        row.broker_stop_order_no = Some(ono);
                                        row.broker_stop_org_no =
                                            if org.is_empty() { None } else { Some(org) };
                                        row.broker_stop_trigger_price = Some(stop_trigger);
                                        row.broker_stop_limit_price = Some(stop_limit);
                                        row.broker_stop_trigger_source = Some(stop_source.into());
                                        push_event(
                                            &mut updated.events,
                                            new_event(
                                                "order",
                                                "info",
                                                Some(&row.code),
                                                Some(&row.name),
                                                format!("브로커 잔류 보호스톱 {stop}{} 발주(OCO)", if money.is_us() { "달러" } else { "원" }),
                                                updated.config.dry_run,
                                                None,
                                            ),
                                        );
                                    }
                                    Err(_err) => {
                                        push_event(
                                            &mut updated.events,
                                            new_event(
                                                "risk",
                                                if child.unresolved() { "error" } else { "warning" },
                                                Some(&row.code),
                                                Some(&row.name),
                                                row.last_order_message.clone().unwrap_or_else(|| "보호 주문 접수 미확인 · 추가 주문 보류".into()),
                                                updated.config.dry_run,
                                                None,
                                            ),
                                        );
                                    }
                                }
                            }
                        }
                        push_event(
                            &mut updated.events,
                            new_event(
                                "order",
                                "info",
                                Some(&row.code),
                                Some(&row.name),
                                match note.as_deref() {
                                    Some(note) => format!(
                                        "{} {}주 주문 접수 ({})",
                                        candidate.signal_label, quantity, note
                                    ),
                                    None => {
                                        format!(
                                            "{} {}주 주문 접수",
                                            candidate.signal_label, quantity
                                        )
                                    }
                                },
                                false,
                                Some(order_id),
                            ),
                        );
                        expected_revision = self
                            .persist_job_update(
                                &state.data_root,
                                user_id,
                                mode,
                                workspace_kind,
                                expected_revision,
                                &execution_account,
                                updated.clone(),
                            )
                            .await?;
                    }
                    Err(err) => {
                        let egress_revision = expected_revision;
                        mark_live_order_intent_unknown(&mut updated.fills, &intent_id, &err)?;
                        expected_revision = self
                            .mark_persisted_live_order_intent_unknown(
                                &state.data_root,
                                user_id,
                                mode,
                                workspace_kind,
                                job_id,
                                expected_revision,
                                &intent_id,
                                &err,
                            )
                            .await?;
                        if let Some(stop) = row.broker_stop_protection.as_mut().filter(|stop| stop.exit_attempt_id.as_ref() == Some(&intent_id)) {
                            let observation_revision = stop.owner_ack.as_ref()
                                .map_or(egress_revision, |ack| ack.owner_accounting_revision);
                            broker_stop::exit_disposition(stop, Some(&err), observation_revision);
                            super::protect_ledger::copy_runtime_projection(&mut updated, row);
                        }
                        row.last_order_action = Some(candidate.signal_label.to_string());
                        let outcome = super::order_outcome::error_outcome(&err);
                        if !matches!(outcome, super::order_outcome::Outcome::NotSent | super::order_outcome::Outcome::Rejected(_)) {
                            super::approval::consume_candidate(&mut updated.approval_candidates, &candidate.signal_key);
                        }
                        row.last_order_status = Some(super::order_outcome::status(&outcome).into());
                        row.last_order_message = Some(super::order_outcome::message(&outcome).into());
                        super::protect_ledger::sync_slots(row, &updated.fills, &today);
                        super::protect_ledger::copy_runtime_projection(&mut updated, row);
                        if let Some(status) = super::order_outcome::attempt_status(&outcome) {
                            updated.runtime.total_failures += 1;
                            super::portfolio_risk::push_order_attempt(
                                &mut updated.runtime.order_attempts, action, status,
                            );
                        }
                        updated.runtime.last_error = Some(err.to_string());
                        push_event(
                            &mut updated.events,
                            new_event(
                                "order",
                                "error",
                                Some(&row.code),
                                Some(&row.name),
                                super::order_outcome::message(&outcome).into(),
                                false,
                                None,
                            ).alert("order_rejected"),
                        );
                        expected_revision = self
                            .persist_job_update(
                                &state.data_root,
                                user_id,
                                mode,
                                workspace_kind,
                                expected_revision,
                                &execution_account,
                                updated.clone(),
                            )
                            .await?;
                    }
                }
                #[cfg(test)]
                if protected_deadline.is_some() {
                    let _ = TEST_STOP_EGRESS_SAVED.try_with(|inspect| inspect());
                }
                if matches!(candidate.side, Side::Buy) {
                    remaining_buy_candidates = remaining_buy_candidates.saturating_sub(1);
                }
            }
        } // quote-only protection pass, then historical strategy pass

        // L4: this cycle consumed the rebalance window for the period, so lock new
        // entries until the period rolls over (no-op for continuous cadence).
        if rebalance_allows_entry {
            if let Some(period) = rebalance_period {
                updated.runtime.last_rebalance_period = Some(period);
            }
        }

        updated.stocks = next_rows;
        let benchmark_prices = fetch_gateway_benchmark_prices(
            &state.http,
            &state.gateway_internal_url,
            user_id,
            "prod",
            &updated.stocks,
            &updated.config.stocks,
        )
        .await;
        if updated.config.dry_run {
            refresh_dry_run_job_snapshots(&mut updated, &execution_settings);
            updated.account_positions = updated
                .stocks
                .iter()
                .filter_map(|row| {
                    let quantity = row.strategy_qty.unwrap_or_default();
                    (quantity > 0).then(|| super::WatchBotAccountPosition {
                        stock_code: row.code.clone(),
                        stock_name: row.name.clone(),
                        quantity,
                        avg_price: row.strategy_avg_entry_price.map(|price| money.to_ledger(price)),
                        current_price: row.last_price.map(|price| money.to_ledger(price)),
                        eval_amount: row.strategy_market_value,
                    })
                })
                .collect();
        } else {
            if let Some(summary) = balance_summary.as_ref() {
                updated.account = build_gateway_account_snapshot(&updated.config, summary, account_has_holdings);
            }
            updated.account_positions = holdings_map
                .values()
                .map(|holding| super::WatchBotAccountPosition {
                    stock_code: holding.stock_code.clone(),
                    stock_name: holding.stock_name.clone(),
                    quantity: holding.quantity,
                    avg_price: holding.avg_price,
                    current_price: holding.current_price,
                    eval_amount: holding.eval_amount,
                })
                .collect();
            updated
                .account_positions
                .sort_by(|left, right| left.stock_code.cmp(&right.stock_code));
            updated.performance = rebuild_job_performance(
                updated.performance,
                &updated.stocks,
                &updated.account,
                money,
            );
        }
        if let Some(note) = equity_gate_note.take() {
            updated.account.note = Some(note);
        }
        super::freshness::aggregate_protection(&mut updated);
        let (daily_entries, rejection_samples, rejection_rate_pct) =
            super::portfolio_risk::activity_usage(
                &updated.runtime.order_attempts,
                &updated.config.risk_policy,
                Utc::now().timestamp(),
                money,
            );
        updated.runtime.risk_usage.daily_entry_orders = daily_entries;
        updated.runtime.risk_usage.rejection_samples = rejection_samples;
        updated.runtime.risk_usage.rejection_rate_pct = rejection_rate_pct;
        updated.runtime.risk_usage.updated_at = Some(now_rfc3339());
        push_equity_point(&mut updated.equity_curve, &mut updated.performance);
        push_symbol_curve_points(
            &mut updated.symbol_curves,
            &updated.performance,
            &updated.stocks,
            money,
        );
        push_benchmark_curve_points(&mut updated.benchmark_curves, &benchmark_prices);
        set_runtime_checkpoint(
            &mut updated.runtime,
            if runtime_event.is_some() {
                "event_complete"
            } else {
                "cycle_complete"
            },
            if runtime_event.is_some() {
                "실시간 사건 평가와 저장을 마쳤습니다."
            } else {
                "이번 감시 사이클 저장을 마치고 다음 실행을 기다립니다."
            },
        );
        if let Some(record) = runtime_event.filter(|_| !protection_fill_deferred) {
            super::event_runtime::mark_runtime_event_processed(&mut updated, &record.dedupe_key)?;
        }
        if protection_fill_deferred {
            set_runtime_checkpoint(&mut updated.runtime, "protect_gap_pending", "체결 이전 봉 누락으로 체결 사건을 보존합니다. 실시간 우선 청산은 계속 확인합니다.");
        }
        if !super::cycle_metrics::is_logical() {
            if let Some(metrics) =
                self.last_cycle_metrics(&runtime_key(user_id, mode, workspace_kind, job_id))
            {
                updated.runtime.last_cycle_metrics = Some(metrics);
            }
        }
        self.persist_job_update(
            &state.data_root,
            user_id,
            mode,
            workspace_kind,
            expected_revision,
            &execution_account,
            updated,
        )
        .await?;
        if protection_fill_deferred { Err("PROTECT_GAP_PENDING: 체결 이전 봉 확보 대기".into()) } else { Ok(()) }
    }
}

fn mark_account_unconfirmed(job: &mut WatchBotPersistedJob) {
    job.account.deposit = None;
    job.account.purchase_amount = None;
    job.account.eval_amount = None;
    job.account.total_eval = None;
    job.account.available_cash = None;
    job.account.total_equity = None;
    job.account.source = "unavailable".into();
    job.account.note = Some("계좌 미확인".into());
    job.account.updated_at = Some(now_rfc3339());
}

fn extract_broker_order_id(payload: &serde_json::Value) -> Option<String> {
    super::order_outcome::accepted_order_id(payload)
}

pub(super) fn extract_broker_org_no(payload: &serde_json::Value) -> Option<String> {
    let paths = [
        &["data", "org_no"][..],
        &["output", "KRX_FWDG_ORD_ORGNO"][..],
        &["output", "krx_fwdg_ord_orgno"][..],
        &["kis", "output", "KRX_FWDG_ORD_ORGNO"][..],
        &["kis", "output", "krx_fwdg_ord_orgno"][..],
    ];
    paths.into_iter().find_map(|path| {
        let value = path
            .iter()
            .try_fold(payload, |value, key| value.get(*key))?;
        value
            .as_str()
            .map(str::trim)
            .filter(|value| !value.is_empty())
            .map(str::to_string)
    })
}

pub(super) fn extract_broker_ord_dvsn(payload: &serde_json::Value) -> Option<String> {
    let paths = [
        &["data", "ord_dvsn"][..],
        &["kis", "output", "ORD_DVSN"][..],
        &["kis", "output", "ord_dvsn"][..],
    ];
    paths.into_iter().find_map(|path| {
        let value = path
            .iter()
            .try_fold(payload, |value, key| value.get(*key))?;
        value
            .as_str()
            .map(str::trim)
            .filter(|value| !value.is_empty())
            .map(str::to_string)
    })
}

pub(super) fn extract_broker_venue(payload: &serde_json::Value) -> Option<String> {
    let paths = [
        &["data", "excg_id"][..],
        &["kis", "output", "EXCG_ID_DVSN_CD"][..],
        &["kis", "output", "excg_id_dvsn_cd"][..],
    ];
    paths.into_iter().find_map(|path| {
        let value = path
            .iter()
            .try_fold(payload, |value, key| value.get(*key))?;
        let venue = value.as_str()?.trim();
        matches!(venue, "KRX" | "NXT" | "SOR").then(|| venue.to_string())
    })
}

/// True when any node in the plan references a `fund.*` source (테마 E §1.5),
/// so the per-symbol fundamentals fetch is only paid for value/quality screens.
fn graph_plan_uses_fundamentals(plan: &crate::graph_runtime::model::RuntimeGraphPlan) -> bool {
    plan.nodes
        .values()
        .any(|node| node.data.values().any(json_value_mentions_fund))
}

fn json_value_mentions_fund(value: &serde_json::Value) -> bool {
    match value {
        serde_json::Value::String(text) => text.contains("fund."),
        serde_json::Value::Array(items) => items.iter().any(json_value_mentions_fund),
        serde_json::Value::Object(map) => map.values().any(json_value_mentions_fund),
        _ => false,
    }
}

/// Get-or-fetch per-symbol fundamentals using the job's resolved market.
async fn load_symbol_fundamentals(
    state: &EngineState,
    market: &str,
    code: &str,
) -> std::collections::BTreeMap<String, f64> {
    let code = if market == "kr" { code.strip_prefix('A').unwrap_or(code) } else { code };
    let today = crate::util::today_kst_date().format("%Y-%m-%d").to_string();
    let cache_key = format!("{market}:{code}");
    if let Some(cached) = state.fundamentals.get_fresh(&cache_key, &today) {
        return cached;
    }
    let fetched = crate::context_service::load_fundamentals(
        &state.http,
        &state.context_service_url,
        market,
        code,
        &today,
    )
    .await;
    state.fundamentals.put(&cache_key, today, fetched.clone());
    fetched
}

/// Batch-load fundamentals for the whole working set and add cross-sectional
/// derived keys (테마 E §1.5 Layer2). For each fundamental field present across the
/// universe, injects `<field>_pct` (percentile rank 0–100) and `<field>_z`
/// (z-score) into every symbol's map, so a `fund.roe_pct > 90` (top-decile ROE) /
/// `fund.per_pct < 20` (cheapest quintile) screen resolves through the existing
/// `fund.*` operand path — no new operand type. Returns code(upper) -> map.
async fn load_working_set_fundamentals(
    state: &EngineState,
    market: &str,
    rows: &[WatchBotStockRuntime],
) -> HashMap<String, BTreeMap<String, f64>> {
    let _metrics_stage = enter(Stage::QuotesPrefilter);
    use futures::StreamExt;
    // Dedup up front (preserves the old contains_key skip; first occurrence wins
    // trivially since every fetch for a code is identical).
    let mut seen: std::collections::HashSet<String> = std::collections::HashSet::new();
    let codes: Vec<String> = rows
        .iter()
        .map(|row| row.code.to_uppercase())
        .filter(|code| seen.insert(code.clone()))
        .collect();
    // Bounded-concurrency fetch (2026-07-25): fundamentals come from the
    // context-service HTTP API (per-KST-day cached in state.fundamentals, RwLock)
    // — NOT the LS pace() gate — so per-symbol calls are safe to overlap. The old
    // strictly sequential await stalled whole universe-scan cycles on value
    // screens (working set × 2 HTTP calls each). Six in flight keeps the burst
    // modest; results land in a code-keyed map, so completion order is
    // irrelevant and the merged result is identical to the sequential version.
    let mut per_symbol: HashMap<String, BTreeMap<String, f64>> =
        futures::stream::iter(codes.into_iter().map(|code| async move {
            let values = load_symbol_fundamentals(state, market, &code).await;
            (code, values)
        }))
        .buffer_unordered(6)
        .collect()
        .await;
    enrich_cross_sectional(&mut per_symbol);
    per_symbol
}

/// Inject `<field>_pct`/`<field>_z` cross-sectional keys across the working set.
/// No-op for a single symbol (a universe of one has no cross-section).
fn enrich_cross_sectional(per_symbol: &mut HashMap<String, BTreeMap<String, f64>>) {
    if per_symbol.len() < 2 {
        return;
    }
    let codes: Vec<String> = per_symbol.keys().cloned().collect();
    let mut fields = std::collections::BTreeSet::new();
    for map in per_symbol.values() {
        for key in map.keys() {
            fields.insert(key.clone());
        }
    }
    for field in fields {
        let values: Vec<Option<f64>> = codes
            .iter()
            .map(|code| per_symbol.get(code).and_then(|m| m.get(&field).copied()))
            .collect();
        let pct = crate::cross_sectional::percentile_ranks(&values);
        let zscore = crate::cross_sectional::zscores(&values);
        for (index, code) in codes.iter().enumerate() {
            let Some(map) = per_symbol.get_mut(code) else {
                continue;
            };
            if let Some(p) = pct[index] {
                map.insert(format!("{field}_pct"), p);
            }
            if let Some(z) = zscore[index] {
                map.insert(format!("{field}_z"), z);
            }
        }
    }
}

fn n18_block_candidate(
    row: &mut WatchBotStockRuntime,
    signal_label: &str,
    domestic: bool,
    now: chrono::DateTime<Utc>,
) -> bool {
    if let Err(error) = crate::n18_order_guard::policy().check(
        now,
        domestic,
        crate::n18_order_guard::Operation::New,
    ) {
        let code = error
            .downcast_ref::<crate::n18_order_guard::Denial>()
            .map(|d| d.code.as_str())
            .unwrap_or("n18_invalid_order_command");
        record_blocked_attempt(row, signal_label, code, &error.to_string());
        true
    } else {
        false
    }
}

/// 진입 후 브로커 잔류 보호 스톱(SELL 스탑지정가)을 발주한다. KIS `CNDT_PRIC`(트리거)
/// + 지정가. 응답에서 (주문번호 ODNO, 거래소조직번호 KRX_FWDG_ORD_ORGNO)를 돌려
/// OCO 취소에 쓴다.
/// 종목의 확인된 미국 거래소를 증권사 손절 계약 거래소(NAS/NYS/AMS)로 옮긴다. 추측 금지.
pub(super) fn us_stop_venue(stock: &WatchBotStock) -> Result<&'static str, String> {
    match overseas_order_exchange(stock)? {
        "NASD" => Ok("NAS"),
        "NYSE" => Ok("NYS"),
        "AMEX" => Ok("AMS"),
        _ => Err(format!("{}의 미국 거래소 미확인", stock.code)),
    }
}

async fn place_broker_stop(
    cycle: &super::model::broker_stop::Cycle<'_>,
    operation: &str,
    scope: &str,
    command: serde_json::Value,
) -> Result<(String, String), String> {
    cycle.register(&command, operation, scope).await?;
    send_registered_broker_stop(cycle, command).await
}

pub(super) async fn send_registered_broker_stop(
    cycle: &super::model::broker_stop::Cycle<'_>,
    command: serde_json::Value,
) -> Result<(String, String), String> {
    let response = cycle.gateway.dispatch("decision_input", command).await?;
    let id = extract_broker_order_id(&response)
        .ok_or_else(|| "보호 주문 접수 여부 미확인 · 유효한 주문번호가 없습니다".to_string())?;
    let organization = extract_broker_org_no(&response).unwrap_or_default();
    Ok((id, organization))
}

/// Live account exposure inputs. One unknown holding evaluation makes the
/// whole exposure unknown (BUY only); it is never counted as 0.
fn live_risk_holdings(holdings: &HashMap<String, GatewayHolding>) -> Option<Vec<(String, u64)>> {
    holdings
        .iter()
        .map(|(symbol, holding)| holding.eval_amount.map(|amount| (symbol.clone(), amount)))
        .collect()
}

// M1/D2: 공식 달력(wts-calendar.json) + 공용 계약(D515~D518)으로 KIS 국내 주문 라우팅을
// 산출한다. 명시 거래소가 선택된 경우 직접 전달하고, 계산 결과와 다르면 사후 덮어쓰기 대신
// fail-closed 한다.
fn resolve_kis_domestic_route_live(
    data_root: &str,
    now_ts: i64,
    order_is_limit: bool,
    explicit_venue: Option<&str>,
) -> Result<(String, bool, String), String> {
    let intent = if order_is_limit { "limit" } else { "market" };
    let requested = explicit_venue.unwrap_or("");
    let out = crate::order_api::resolve_domestic_live_routing(
        data_root, "kis", now_ts, intent, requested,
    )?;
    if !out.allowed {
        return Err(out.block_reason_code);
    }
    if let Some(explicit) = explicit_venue {
        if out.resolved_venue != explicit {
            return Err(format!(
                "요청 거래소 {explicit} 와 계산 거래소 {} 가 다릅니다",
                out.resolved_venue
            ));
        }
    }
    Ok((out.order_type_code, out.zero_price, out.resolved_venue))
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::graph_runtime::interpreter::GraphOrderSize;

    /// M1/D2/D515~D517: 달력 기반 공용 계약으로 명시·미지정 거래소·휴장·수능일 경계를 검증한다.
    #[test]
    fn kis_domestic_route_honors_explicit_venue() {
        use crate::calendar_contract::{boundary_proof_id, BoundaryOverrides, BoundaryWindow, Contract};
        use crate::wts_calendar::types::CalendarState;
        let ts = |rfc3339: &str| {
            chrono::DateTime::parse_from_rfc3339(rfc3339)
                .expect("valid RFC3339")
                .timestamp()
        };
        let temp = crate::test_temp::TestTempDir::new("cm02-eval-kis-route");
        let root = temp.path().to_path_buf();
        let d_open = chrono::NaiveDate::from_ymd_opt(2026, 10, 6).unwrap();
        let d_holiday = chrono::NaiveDate::from_ymd_opt(2026, 10, 9).unwrap();
        let d_suneung = chrono::NaiveDate::from_ymd_opt(2026, 11, 19).unwrap();

        let mut suneung_krx =
            crate::candle_expectations::tests::entry("kr", "krx", d_suneung, CalendarState::ConfirmedOpen);
        let mut suneung_bounds = BoundaryOverrides {
            suppressed_windows: vec![],
            timezone: "Asia/Seoul".into(),
            windows: vec![BoundaryWindow {
                window_code: "regular".into(),
                start: "10:00:00".into(),
                end: "16:30:00".into(),
            }],
            candle_slot_contract_sha256: Contract::load().unwrap().sha256,
            boundary_proof_id: String::new(),
        };
        let sources = suneung_krx
            .proof
            .source_refs
            .iter()
            .cloned()
            .zip(suneung_krx.proof.source_row_hashes.iter().cloned())
            .collect::<Vec<_>>();
        suneung_bounds.boundary_proof_id =
            boundary_proof_id("kr", "krx", &suneung_krx.date, &suneung_bounds, &sources);
        suneung_krx.boundary_overrides = Some(suneung_bounds);

        let entries = vec![
            crate::candle_expectations::tests::entry("kr", "krx", d_open, CalendarState::RuleProjectedOpen),
            crate::candle_expectations::tests::entry("kr", "nxt", d_open, CalendarState::RuleProjectedOpen),
            crate::candle_expectations::tests::entry("kr", "krx", d_holiday, CalendarState::ConfirmedClosed),
            crate::candle_expectations::tests::entry("kr", "nxt", d_holiday, CalendarState::ConfirmedClosed),
            suneung_krx,
        ];
        crate::wts_calendar::write_fixture(&root, entries);
        let root_str = root.to_str().unwrap();

        // D516: 16:30 Some("NXT") limit -> ("00", false, "NXT"); None -> ("41", false, "KRX").
        assert_eq!(
            super::resolve_kis_domestic_route_live(root_str, ts("2026-10-06T16:30:00+09:00"), true, Some("NXT")),
            Ok(("00".to_string(), false, "NXT".to_string()))
        );
        assert_eq!(
            super::resolve_kis_domestic_route_live(root_str, ts("2026-10-06T16:30:00+09:00"), true, None),
            Ok(("41".to_string(), false, "KRX".to_string()))
        );
        // D517 P3-PostClose-A: 15:45 Some("KRX") limit -> ("06", true, "KRX"), market -> Err.
        assert_eq!(
            super::resolve_kis_domestic_route_live(root_str, ts("2026-10-06T15:45:00+09:00"), true, Some("KRX")),
            Ok(("06".to_string(), true, "KRX".to_string()))
        );
        assert!(super::resolve_kis_domestic_route_live(
            root_str,
            ts("2026-10-06T15:45:00+09:00"),
            false,
            Some("KRX"),
        )
        .is_err());
        // D517 P3-FailClosed: 09:00:15 Some("NXT") limit -> Err.
        assert!(super::resolve_kis_domestic_route_live(
            root_str,
            ts("2026-10-06T09:00:15+09:00"),
            true,
            Some("NXT"),
        )
        .is_err());
        // D515 P1-Auto-KRX + P1-K1: 08:35 None limit -> ("00", false, "KRX").
        assert_eq!(
            super::resolve_kis_domestic_route_live(root_str, ts("2026-10-06T08:35:00+09:00"), true, None),
            Ok(("00".to_string(), false, "KRX".to_string()))
        );
        // D2: holiday (2026-10-09 10:00) and missing calendar -> Err.
        assert!(super::resolve_kis_domestic_route_live(
            root_str,
            ts("2026-10-09T10:00:00+09:00"),
            true,
            None,
        )
        .is_err());
        let absent = crate::test_temp::TestTempDir::new("cm02-eval-kis-absent");
        assert!(super::resolve_kis_domestic_route_live(
            absent.path().to_str().unwrap(),
            ts("2026-10-06T10:00:00+09:00"),
            true,
            None,
        )
        .is_err());
        // D2: Suneung boundary_overrides (regular 10:00~16:30) at 15:50 None limit -> ("00", false, "KRX").
        assert_eq!(
            super::resolve_kis_domestic_route_live(root_str, ts("2026-11-19T15:50:00+09:00"), true, None),
            Ok(("00".to_string(), false, "KRX".to_string()))
        );
    }

    #[test]
    fn paper_cash_seeds_only_new_jobs_and_live_still_requires_confirmed_equity() {
        use serde_json::json;
        let confirmed = GatewayBalanceSummary {
            deposit: 1000, settlement_deposit: Some(1000), total_eval: Some(1180),
            purchase_amount: 0, eval_amount: 0, ..Default::default()
        };
        for (dry_run, initial, cash, summary, expected) in [
            (true, 0, 0, None, (12_345, 12_345)),
            (true, 5_000, 0, None, (5_000, 0)),
            (true, 5_000, 77, None, (5_000, 77)),
            (false, 0, 0, None, (0, 0)),
            (false, 0, 0, Some(&confirmed), (1, 1)),
        ] {
            let mut job: WatchBotPersistedJob = serde_json::from_value(json!({
                "config":{"id":"seed","name":"seed","strategy_name":"seed","dry_run":dry_run},
                "performance":{"initial_capital":initial,"cash_balance":cash}
            })).unwrap();
            // Use the same normalized starting amount the live cycle passes.
            let starting_cash = if dry_run { 12_345 } else { 1 };
            seed_evaluation_performance(&mut job, starting_cash, summary, false);
            assert_eq!((job.performance.initial_capital, job.performance.cash_balance), expected,
                "dry_run={dry_run}, initial={initial}, cash={cash}, confirmed={}", summary.is_some());
        }
    }

    async fn swp4f2_cycle(confirmed: bool, fill_event: bool) -> WatchBotPersistedJob {
        use axum::{Json, Router};
        use serde_json::json;
        let test_temp = crate::test_temp::TestTempDir::new("swp4f2");
        let root = test_temp.path().to_path_buf();
        let app = Router::new().fallback(move |request: axum::extract::Request| async move {
            assert_eq!(request.method(), axum::http::Method::GET, "no order calls");
            let value = match request.uri().path() {
                "/api/markets/realtime/prices" => json!({"quotes":[{"code":"005930","price":90.0,"recv_ts":Utc::now().timestamp_millis()}]}),
                "/api/domestic-stock/account/holdings" => json!({"data":[{"stock_code":"005930","quantity":2,"avg_price":100,"current_price":90,"eval_amount":180}]}),
                "/api/domestic-stock/account/balance" if confirmed => json!({"data":{"deposit":1000,"settlement_deposit":1000,"total_eval":1180,"purchase_amount":200,"eval_amount":180}}),
                "/api/domestic-stock/account/balance" => json!({"data":{"purchase_amount":200,"eval_amount":180,"profit_loss":-20}}),
                "/api/domestic-stock/order/pending" => json!({"data":{"orders":[]}}),
                "/api/domestic-stock/order/history" => json!({"data":{"orders":[]}}),
                _ => json!({}),
            };
            Json(value)
        });
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let base = format!("http://{}", listener.local_addr().unwrap());
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap(); });
        let state = Arc::new(crate::series_fetch::tests::n7f_test_state(&root, &base));
        let manager = &state.watch_bot;
        let now = now_rfc3339();
        let mut job: WatchBotPersistedJob = serde_json::from_value(json!({
            "config":{"id":"f2","name":"fixture","strategy_name":"fixture","strategy_kind":"graph",
                "enabled":true,"dry_run":false,"execution_provider":"kiwoom","execution_profile":"prod",
                "market_session":"J","signal_timeframe":"1d","allow_overnight":true,
                "protective_stop_price":95.0,"auto_sell":true,"stocks":[{"code":"005930"}],
                "builder_state":{"algorithm":{"graph":{"entryTrigger":"bar_close","nodes":[
                    {"id":"trigger","kind":"trigger","data":{"trigger":"bar_close"}},
                    {"id":"buy","kind":"action","data":{"action":"buy"}}],
                    "edges":[{"source":"trigger","target":"buy"}]}}}},
            "fills":[{"id":"owned","timestamp":now,"stock_code":"005930","side":"BUY","provider":"kiwoom",
                "profile":"prod","client_intent_id":"owned","order_id":"1001","submitted_quantity":2,
                "quantity":if fill_event {0} else {2},"price":100,"gross_amount":200,"net_amount":200,
                "remaining_quantity":if fill_event {2} else {0},"reconciliation_status":if fill_event {"submitted"} else {"filled"}}]
        })).unwrap();
        let record = if fill_event {
            let event = WatchBotRuntimeEventEnvelope {
                kind:"order_fill".into(),provider:"kiwoom".into(),profile:"prod".into(),market:"kr".into(),
                symbol:"005930".into(),order_id:Some("1001".into()),fill_id:Some("fill-1".into()),
                side:Some("BUY".into()),fill_qty:Some(2),fill_price:Some(100.0),
                event_at:now.clone(),received_at:now,source:"fixture".into(),..Default::default()
            };
            super::super::event_runtime::accept_runtime_event(&mut job, event).unwrap();
            Some(job.runtime_events[0].clone())
        } else { None };
        let mut workspace = empty_workspace("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER);
        workspace.kill_switch = true;
        workspace.jobs.push(job);
        manager.inner.lock().await.workspaces.insert(workspace_key("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER), workspace);
        tokio::time::timeout(std::time::Duration::from_secs(5), manager.evaluate_job_once_measured(
            state.clone(), "fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER, "f2", record.as_ref(),
        )).await.expect("cash unknown must not sleep/retry the head event").unwrap();
        let job = manager.workspace_snapshot("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER).await.jobs.remove(0);
        server.abort();
        job
    }

    #[tokio::test]
    async fn swp4f2_kiwoom_missing_cash_still_evaluates_protection() {
        let job = swp4f2_cycle(false, false).await;
        assert_eq!(job.account.available_cash, None);
        assert_eq!(job.account_positions[0].quantity, 2);
        assert_eq!(job.runtime.total_cycles, 1);
        assert!(job.events.iter().any(|e| e.message == "전체 주문 중지 · 신호만 확인"), "protection decision not reached: {:?}", job.events);
        assert_eq!(job.runtime.total_orders, 0);
    }

    #[tokio::test]
    async fn swp4f2_missing_cash_consumes_fill_event_without_loop() {
        let job = swp4f2_cycle(false, true).await;
        assert_eq!(job.account.available_cash, None);
        assert_eq!(job.fills[0].quantity, 2);
        assert_eq!(job.runtime_events[0].status, "processed");
        assert!(super::super::event_runtime::next_pending_runtime_event(&job).is_none());
    }

    #[tokio::test]
    async fn swp4f2_confirmed_cash_control() {
        let job = swp4f2_cycle(true, false).await;
        assert_eq!(job.account.available_cash, Some(1000));
        assert_eq!(job.account_positions[0].quantity, 2);
        assert_eq!(job.runtime.total_cycles, 1);
    }

    #[test]
    fn swp4f2_unknown_cash_blocks_buy_but_keeps_sell_and_stop() {
        let config: WatchBotJobConfig = serde_json::from_value(serde_json::json!({
            "id":"f2", "name":"fixture", "strategy_name":"fixture", "auto_sell":true,
            "quantity_per_trade":1,"sell_sizing_basis":"holding_pct","sell_sizing_value":50.0
        })).unwrap();
        let wire: super::super::gateway_types::GatewayBalanceSummaryInput = serde_json::from_value(
            serde_json::json!({"purchase_amount":200,"eval_amount":180,"profit_loss":-20})
        ).unwrap();
        assert!(wire.confirmed().is_none());
        assert!(matches!(desired_order_for_signal(&config,None,&Action::Buy,2,0,None,GraphOrderSize::Full,None,false,0,WatchBotMoney::KRW),
            OrderDecision::Blocked { signal_label:"BUY", .. }));
        let summary = GatewayBalanceSummary { deposit:1000,total_eval:Some(1180),purchase_amount:200,eval_amount:180,settlement_deposit:Some(1000), ..Default::default() };
        let costs = JobExecutionCostSettings::flat(Some(0.0), Some(0.0), 0.0);
        let sizing = build_position_sizing_snapshot(&config, &costs, Some(&holding(2, Some(2))), &summary, true, 90.0, WatchBotMoney::KRW).unwrap();
        let known_sell = desired_order_for_signal(&config,None,&Action::Sell,2,0,Some(&sizing),GraphOrderSize::Full,None,false,0,WatchBotMoney::KRW);
        let unknown_sell = desired_order_for_signal(&config,None,&Action::Sell,2,0,None,GraphOrderSize::Full,None,false,0,WatchBotMoney::KRW);
        assert_eq!(ready_quantity(known_sell), 1);
        assert_eq!(ready_quantity(unknown_sell), 1);
        assert!(matches!(desired_order_for_signal(&config,None,&Action::Buy,0,0,Some(&sizing),GraphOrderSize::Full,None,false,0,WatchBotMoney::KRW),
            OrderDecision::Ready {side:Side::Buy,..}));
        let row = WatchBotStockRuntime::default();
        let stop = protection_order_decision(&row,&[],OrderDecision::None,"",&Default::default(),None,2,true,false,Some("stop"),None);
        assert_eq!(ready_quantity(apply_sell_quantity_ceiling(stop,false,2,Some(&holding(2,Some(1))))),1);
    }

    /// SW-INT2-F2 B1: a holding row whose amounts are null (gateway G1 output,
    /// same shape as swint2_g1_test.go) still deserializes; BUY is blocked,
    /// SELL and the stop keep their quantities.
    #[test]
    fn swint2_f2_null_holding_amounts_block_buy_but_keep_sell_and_stop() {
        let wire: super::super::gateway_types::GatewayHoldingsResponse = serde_json::from_value(serde_json::json!({"data":[
            {"stock_code":"005930","stock_name":"","quantity":2,"avg_price":null,"current_price":null,"eval_amount":null}
        ]})).unwrap();
        let holding = &wire.data[0];
        assert_eq!((holding.quantity, holding.avg_price, holding.eval_amount), (2, None, None));
        let config: WatchBotJobConfig = serde_json::from_value(serde_json::json!({
            "id":"f2b1", "name":"fixture", "strategy_name":"fixture", "auto_sell":true,
            "quantity_per_trade":1,"sell_sizing_basis":"holding_pct","sell_sizing_value":50.0
        })).unwrap();
        let summary = GatewayBalanceSummary { deposit:1000,total_eval:Some(1180),purchase_amount:200,eval_amount:180,settlement_deposit:Some(1000), ..Default::default() };
        let costs = JobExecutionCostSettings::flat(Some(0.0), Some(0.0), 0.0);
        let sizing = build_position_sizing_snapshot(&config, &costs, Some(holding), &summary, true, 90.0, WatchBotMoney::KRW);
        assert!(sizing.is_none(), "unknown holding amount must leave the weight unknown");
        assert!(matches!(desired_order_for_signal(&config,None,&Action::Buy,2,0,sizing.as_ref(),GraphOrderSize::Full,None,false,0,WatchBotMoney::KRW),
            OrderDecision::Blocked { signal_label:"BUY", .. }));
        assert_eq!(ready_quantity(desired_order_for_signal(&config,None,&Action::Sell,2,0,sizing.as_ref(),GraphOrderSize::Full,None,false,0,WatchBotMoney::KRW)), 1);
        let row = WatchBotStockRuntime::default();
        let stop = protection_order_decision(&row,&[],OrderDecision::None,"",&Default::default(),None,2,true,false,Some("stop"),None);
        assert_eq!(ready_quantity(apply_sell_quantity_ceiling(stop,false,2,Some(holding))),2);
    }

    /// SW-INT2-F3 A B-F2-1: one holding without an evaluation makes the live
    /// exposure unknown; an exposure-limited BUY of another symbol is blocked
    /// instead of using last cycle's numbers, and SELL keeps its quantity.
    #[test]
    fn swint2_f3_unknown_holding_value_blocks_exposure_limited_buy_but_keeps_sell() {
        let mut unknown = holding(2, Some(2));
        unknown.stock_code = "000660".into();
        unknown.eval_amount = None;
        let known = holding(1, Some(1));
        let holdings = HashMap::from([("000660".to_string(), unknown), ("005930".to_string(), known.clone())]);
        assert!(super::live_risk_holdings(&holdings).is_none(), "unknown evaluation must not count as 0");
        let usage = WatchBotRiskUsage { status: "unavailable".into(), equity: 10_000_000, ..Default::default() };
        let policy: WatchBotRiskPolicy = serde_json::from_value(serde_json::json!({"max_account_gross_exposure_pct": 90.0})).unwrap();
        assert_eq!(super::super::portfolio_risk::exposure_block_reason(&policy, &usage, "005930", 71_000).as_deref(), Some("계좌 미확인"));
        assert_eq!(ready_quantity(apply_sell_quantity_ceiling(sell("SELL", 1), false, 1, Some(&known))), 1);
    }

    /// SW-INT2-F3 A N-F2-1: a blank overseas sellable quantity is unknown, so
    /// SELL and the stop are capped by the held quantity instead of stopping at 0.
    #[test]
    fn swint2_f3_blank_overseas_sellable_quantity_keeps_sell_and_stop() {
        use super::super::gateway::overseas_available_quantity as sellable;
        assert_eq!(sellable(&serde_json::json!({"ord_psbl_qty": ""})), None);
        assert_eq!(sellable(&serde_json::json!({})), None);
        assert_eq!(sellable(&serde_json::json!({"ord_psbl_qty": "1"})), Some(1));
        assert_eq!(sellable(&serde_json::json!({"ord_psbl_qty": 0})), Some(0));
        let held = holding(2, sellable(&serde_json::json!({"ord_psbl_qty": ""})));
        assert_eq!(ready_quantity(apply_sell_quantity_ceiling(sell("SELL", 2), false, 2, Some(&held))), 2);
        let row = WatchBotStockRuntime::default();
        let stop = protection_order_decision(&row,&[],OrderDecision::None,"",&Default::default(),None,2,true,false,Some("stop"),None);
        assert_eq!(ready_quantity(apply_sell_quantity_ceiling(stop, false, 2, Some(&held))), 2);
    }

    #[test]
    fn swp4f1_broker_response_carries_original_venue_and_division() {
        let payload = serde_json::json!({"data": {"excg_id": "NXT", "ord_dvsn": "00"}});
        assert_eq!(extract_broker_venue(&payload).as_deref(), Some("NXT"));
        assert_eq!(extract_broker_ord_dvsn(&payload).as_deref(), Some("00"));
        assert_eq!(
            extract_broker_venue(&serde_json::json!({"data": {"excg_id": "BOGUS"}})),
            None
        );
        assert_eq!(extract_broker_ord_dvsn(&serde_json::json!({"data": {}})), None);
    }

    #[test]
    fn swp4_unconfirmed_cycle_preserves_account_positions_and_pending_events() {
        let mut job: WatchBotPersistedJob = serde_json::from_value(serde_json::json!({
            "config":{"id":"fixture","name":"fixture","strategy_name":"fixture"},
            "account":{"deposit":123,"updated_at":"2026-10-20T10:00:00Z"},
            "account_positions":[{"stock_code":"005930","quantity":2}],
            "fills":[{"id":"pending","stock_code":"005930","quantity":0,"remaining_quantity":2}]
        }))
        .unwrap();
        let before = serde_json::to_value(&job).unwrap();
        mark_account_unconfirmed(&mut job);
        let after = serde_json::to_value(&job).unwrap();
        assert_eq!(job.account.deposit, None);
        assert_ne!(job.account.updated_at.as_deref(), Some("2026-10-20T10:00:00Z"));
        assert_eq!(job.account.source, "unavailable");
        assert_eq!(job.account.note.as_deref(), Some("계좌 미확인"));
        assert_eq!(after["fills"], before["fills"]);
        assert_eq!(after["account_positions"], before["account_positions"]);
        assert_eq!(job.runtime.total_cycles, 0);
        assert!(job.runtime.last_error.is_none());
    }


    fn sell(signal_label: &'static str, quantity: u64) -> OrderDecision {
        OrderDecision::Ready {
            side: Side::Sell,
            quantity,
            signal_label,
            note: None,
        }
    }

    fn ready_quantity(decision: OrderDecision) -> u64 {
        match decision {
            OrderDecision::Ready {
                side: Side::Sell,
                quantity,
                ..
            } => quantity,
            other => panic!("SELL Ready가 아님: {other:?}"),
        }
    }

    fn holding(quantity: u64, available_quantity: Option<u64>) -> GatewayHolding {
        GatewayHolding {
            stock_code: "005930".to_string(),
            stock_name: "삼성전자".to_string(),
            quantity,
            available_quantity,
            avg_price: Some(70_000),
            current_price: Some(71_000),
            eval_amount: Some(quantity.saturating_mul(71_000)),
        }
    }

    #[test]
    fn n18_bot_block_records_failure_without_acceptance_or_stop_removal() {
        let at = chrono::DateTime::parse_from_rfc3339("2026-09-14T07:00:00Z")
            .unwrap()
            .with_timezone(&Utc);
        for signal in ["BUY", "SELL", "PROTECTIVE_SELL", "FORCE_SELL"] {
            let mut row = WatchBotStockRuntime::default();
            row.broker_stop_order_no = Some("fixture-stop".into());
            row.broker_stop_org_no = Some("fixture-org".into());
            // W5 removed the evening blanket block for a supported policy.
            assert!(crate::n18_order_guard::policy().supported);
            assert!(!n18_block_candidate(&mut row, signal, true, at));
            assert!(row.last_attempt_at.is_none());
            // A real policy denial still records failure without acceptance
            // or removal of the existing broker stop.
            record_blocked_attempt(&mut row, signal, "n18_policy_unavailable", "fixture policy unavailable");
            assert_eq!(
                row.last_order_status.as_deref(),
                Some("n18_policy_unavailable")
            );
            assert!(row.last_attempt_at.is_some());
            assert!(row.last_order_at.is_none());
            assert_eq!(row.broker_stop_order_no.as_deref(), Some("fixture-stop"));
            assert_eq!(row.broker_stop_org_no.as_deref(), Some("fixture-org"));
            assert!(!n18_block_candidate(&mut row, signal, false, at));
        }
    }

    #[test]
    fn dry_run_sell_paths_use_only_job_owned_quantity() {
        for signal_label in ["SELL", "PROTECTIVE_SELL", "FORCE_SELL", "LONG_HORIZON_SELL"] {
            assert_eq!(
                ready_quantity(apply_sell_quantity_ceiling(
                    sell(signal_label, 3),
                    true,
                    3,
                    None,
                )),
                3,
                "{signal_label}"
            );
        }
        assert!(matches!(
            apply_sell_quantity_ceiling(OrderDecision::None, true, 0, None),
            OrderDecision::None
        ));
    }

    #[test]
    fn live_sell_is_capped_by_owned_and_broker_available_quantity() {
        let account_ten = holding(10, None);
        let available_two = holding(10, Some(2));
        assert_eq!(
            ready_quantity(apply_sell_quantity_ceiling(
                sell("SELL", 3),
                false,
                3,
                Some(&account_ten),
            )),
            3
        );
        assert_eq!(
            ready_quantity(apply_sell_quantity_ceiling(
                sell("SELL", 3),
                false,
                3,
                Some(&available_two),
            )),
            2
        );
    }

    #[test]
    fn live_sell_without_broker_holding_has_distinct_block_reason() {
        let decision = apply_sell_quantity_ceiling(sell("SELL", 3), false, 3, None);
        match decision {
            OrderDecision::Blocked { message, .. } => {
                assert!(message.contains("계좌"), "{message}");
                assert!(message.contains("확인하지 못"), "{message}");
            }
            other => panic!("SELL Blocked가 아님: {other:?}"),
        }

        let known_zero = holding(3, Some(0));
        let decision = apply_sell_quantity_ceiling(sell("SELL", 3), false, 3, Some(&known_zero));
        match decision {
            OrderDecision::Blocked { message, .. } => {
                assert!(message.contains("0이어서"), "{message}");
                assert!(!message.contains("확인하지 못"), "{message}");
            }
            other => panic!("SELL Blocked가 아님: {other:?}"),
        }
    }
}
