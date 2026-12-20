//! Watch-bot signal/order decisions and pre-live capability gates.
//!
//! P4b makes benchmark readiness a candle-store fact. LS credentials are not a
//! substitute for missing depth because consumer-side self-healing would bypass
//! E1 and the single writer. Saving remains allowed; enabling waits for the
//! ingestion queue to make the canonical store ready.

use std::collections::BTreeMap;

use crate::{
    graph_runtime::{
        interpreter::GraphOrderSize,
        model::{
            build_plan, build_plan_from_builder_state, RuntimeGraphEdge, RuntimeGraphNode,
            RuntimeGraphPlan, RuntimeRiskSettings,
        },
    },
    state::EngineState,
    strategy::{self, Action},
};

use super::{
    sizing::resolve_buy_quantity, JobExecutionSettings, OrderDecision,
    PositionSizingSnapshot, Side, WatchBotJobConfig, WatchBotMoney, WatchBotStock,
};

pub(super) enum ResolvedJobRuntime {
    Legacy {
        entry: Option<crate::dsl::Condition>,
        trading: Option<crate::dsl::Condition>,
        exit: Option<crate::dsl::Condition>,
        risk: crate::graph_runtime::model::RuntimeRiskSettings,
        position_sizing: Option<crate::graph_runtime::model::PositionSizingRule>,
    },
    Graph(Box<RuntimeGraphPlan>),
}

pub(super) fn resolved_job_execution_settings(config: &WatchBotJobConfig) -> JobExecutionSettings {
    JobExecutionSettings {
        paper_starting_cash: if config.dry_run {
            config.paper_starting_cash.max(1)
        } else {
            0
        },
        // AU-W-COST: user-entered job values; the gateway schedule is attached
        // by the evaluation cycle (unknown until read).
        costs: super::cost_schedule::JobCostPolicy::from_job(config),
    }
}

pub(super) fn action_label(action: &Action) -> &'static str {
    match action {
        Action::Buy => "BUY",
        Action::Sell => "SELL",
        Action::Hold => "HOLD",
    }
}

/// Apply a `scale_in`/`scale_out` size directive. `Fraction` is measured against
/// `base` (the episode's first-entry quantity), `HoldingFraction` against the
/// current holding, and `Quantity` is an absolute count capped at `cap`.
fn apply_order_size(size: GraphOrderSize, base: u64, cap: u64, holding_qty: u64) -> u64 {
    if cap == 0 {
        return 0;
    }
    match size {
        GraphOrderSize::Full => cap,
        GraphOrderSize::Fraction(fraction) => {
            let want = (base as f64 * fraction).round();
            if !want.is_finite() || want < 1.0 {
                return 1.min(cap);
            }
            (want as u64).clamp(1, cap)
        }
        GraphOrderSize::HoldingFraction(fraction) => {
            let want = (holding_qty as f64 * fraction).round();
            if !want.is_finite() || want < 1.0 {
                return 1.min(cap);
            }
            (want as u64).clamp(1, cap)
        }
        GraphOrderSize::Quantity(quantity) => quantity.min(cap),
    }
}

pub(super) fn desired_order_for_signal(
    config: &WatchBotJobConfig,
    stock: Option<&WatchBotStock>,
    action: &Action,
    holding_qty: u64,
    pending_qty: u64,
    sizing: Option<&PositionSizingSnapshot>,
    size: GraphOrderSize,
    episode_base_qty: Option<u64>,
    position_adjustment: bool,
    strategy_committed_amount: u64,
    money: WatchBotMoney,
) -> OrderDecision {
    if pending_qty > 0 {
        return OrderDecision::None;
    }
    match action {
        Action::Buy => {
            let Some(sizing) = sizing else {
                return OrderDecision::Blocked {
                    signal_label: "BUY",
                    message: if money.is_us() {
                        "해외 계좌 평가 기준 미확인 · 매수 보류"
                    } else {
                        "계좌 미확인"
                    }.into(),
                };
            };
            let decision = resolve_buy_quantity(
                config,
                stock,
                sizing,
                holding_qty,
                position_adjustment,
                strategy_committed_amount,
                money,
            );
            if let Some(message) = decision.blocked_reason {
                return OrderDecision::Blocked {
                    signal_label: "BUY",
                    message,
                };
            }
            if let Some(full_quantity) = decision.quantity {
                let base = episode_base_qty.unwrap_or(full_quantity);
                let quantity = apply_order_size(size, base, full_quantity, holding_qty);
                if quantity == 0 {
                    return OrderDecision::None;
                }
                return OrderDecision::Ready {
                    side: Side::Buy,
                    quantity,
                    signal_label: "BUY",
                    note: decision.note,
                };
            }
            OrderDecision::None
        }
        Action::Sell if config.auto_sell && holding_qty > 0 => {
            let base = episode_base_qty.unwrap_or(holding_qty);
            let sell_size = if matches!(size, GraphOrderSize::Full) {
                configured_sell_order_size(config)
            } else {
                size
            };
            let quantity = apply_order_size(sell_size, base, holding_qty, holding_qty);
            if quantity == 0 {
                return OrderDecision::None;
            }
            OrderDecision::Ready {
                side: Side::Sell,
                quantity,
                signal_label: "SELL",
                note: None,
            }
        }
        _ => OrderDecision::None,
    }
}

fn configured_sell_order_size(config: &WatchBotJobConfig) -> GraphOrderSize {
    if config
        .sell_sizing_basis
        .eq_ignore_ascii_case("fixed_quantity")
    {
        let quantity = if config.sell_sizing_value.is_finite() && config.sell_sizing_value >= 1.0 {
            config.sell_sizing_value.round() as u64
        } else {
            0
        };
        return if quantity > 0 {
            GraphOrderSize::Quantity(quantity)
        } else {
            GraphOrderSize::Full
        };
    }
    if config.sell_sizing_basis.eq_ignore_ascii_case("holding_pct") {
        let fraction = (config.sell_sizing_value.clamp(0.0, 100.0) / 100.0).max(0.0);
        return if fraction > 0.0 {
            GraphOrderSize::HoldingFraction(fraction)
        } else {
            GraphOrderSize::Full
        };
    }
    GraphOrderSize::Full
}

pub(super) fn resolve_job_runtime(
    state: &EngineState,
    config: &WatchBotJobConfig,
) -> Result<ResolvedJobRuntime, String> {
    if let Some(builder_state) = &config.builder_state {
        let doc = crate::graph_runtime::model::builder_policy_document(builder_state)?;
        let (doc, policy) = super::effective_policy::resolve(&doc, config)?;
        let mut builder = builder_state.clone();
        builder["risk"] = serde_json::to_value(&doc.risk).map_err(|e| e.to_string())?;
        if let Some(mut plan) = build_plan_from_builder_state(&builder, &config.params)? {
            plan.risk.policy = policy;
            plan.position_sizing = crate::graph_runtime::model::validate_position_sizing(&doc)?;
            return Ok(ResolvedJobRuntime::Graph(Box::new(plan)));
        }
        strategy::ensure_builder_state_runtime_supported(&builder)?;
        let (entry, trading, exit) = strategy::conditions_from_builder_state_staged(&builder)?;
        crate::graph_runtime::model::validate_strategy_risk_configs(&doc)?;
        let mut risk = crate::graph_runtime::model::collect_strategy_risk_settings(&doc)?;
        risk.policy = policy;
        return Ok(ResolvedJobRuntime::Legacy {
            entry, trading, exit, risk,
            position_sizing: crate::graph_runtime::model::validate_position_sizing(&doc)?,
        });
    }
    if !config.strategy_id.trim().is_empty() {
        let doc = load_job_strategy_doc(state, config)?;
        return runtime_from_strategy(&doc, config);
    }
    Err("전략을 고르세요".to_string())
}

/// 전략 파라미터·진입 크기 오류로 `resolve_job_runtime` 이 실패한 작업의 보호 전용 런타임.
/// 위험 정책(손절·익절·트레일링·본전·강제청산)만 해석하고 진입·청산 조건과 `position_sizing` 은 비운다.
/// 보유 포지션의 보호 청산을 이어 가기 위한 것이며 신규 진입은 만들지 않는다.
pub(super) fn protection_only_runtime(
    state: &EngineState,
    config: &WatchBotJobConfig,
) -> Result<ResolvedJobRuntime, String> {
    let doc = if let Some(builder_state) = &config.builder_state {
        crate::graph_runtime::model::builder_policy_document_protection_only(builder_state)?
    } else if !config.strategy_id.trim().is_empty() {
        let raw = load_job_strategy_raw(state, config)?;
        crate::parser::parse_yaml_str_protection_only(&raw).map_err(|err| err.to_string())?
    } else {
        return Err("전략을 고르세요".to_string());
    };
    let (doc, policy) = super::effective_policy::resolve_risk(&doc, config)?;
    crate::graph_runtime::model::validate_strategy_risk_configs(&doc)?;
    let mut risk = crate::graph_runtime::model::collect_strategy_risk_settings(&doc)?;
    risk.policy = policy;
    if let Some(plan) = protection_only_graph_plan(risk.clone()) {
        return Ok(ResolvedJobRuntime::Graph(Box::new(plan)));
    }
    Ok(ResolvedJobRuntime::Legacy {
        entry: None, trading: None, exit: None, risk,
        position_sizing: None,
    })
}

/// #162 P1-23: when the strategy's YAML `risk` block declares protective exits, synthesize
/// a pure protection-only graph (no entry/indicator/position-sizing nodes) so the normal
/// graph evaluator runs `stop_loss`/`take_profit`/`trailing_stop`/`break_even`/`time_stop`
/// risk nodes while `protect_ledger::settings` still sees `profit_protect`/`regime_guard`.
fn protection_only_graph_plan(risk: RuntimeRiskSettings) -> Option<RuntimeGraphPlan> {
    let has_time_stop = risk.time_stop_max_bars.is_some() || risk.time_stop_max_days.is_some();
    let rules = [
        (
            "stop_loss",
            risk.stop_loss_pct.is_some() || risk.stop_loss_atr.is_some(),
        ),
        (
            "take_profit",
            risk.take_profit_pct.is_some()
                || risk.take_profit_atr.is_some()
                || risk.take_profit_r_multiple.is_some(),
        ),
        (
            "trailing_stop",
            risk.trailing_stop_pct.is_some() && risk.protection.trail.is_none(),
        ),
        ("break_even", risk.break_even_pct.is_some()),
        ("time_stop", has_time_stop),
    ];
    let has_rule = rules.iter().any(|(_, enabled)| *enabled);
    let has_protection = risk.protection.enabled() || risk.protection.regime.is_some();
    if !has_rule && !has_protection {
        return None;
    }
    let mut trigger = RuntimeGraphNode {
        id: "trigger_bar_close".into(),
        kind: "trigger".into(),
        title: "Bar Close Trigger".into(),
        data: serde_json::Map::new(),
    };
    trigger
        .data
        .insert("trigger".into(), serde_json::Value::String("bar_close".into()));
    let mut nodes = vec![trigger];
    let mut edges = Vec::new();
    if has_rule {
        let mut sell = RuntimeGraphNode {
            id: "action_sell".into(),
            kind: "action".into(),
            title: "Sell".into(),
            data: serde_json::Map::new(),
        };
        sell.data
            .insert("action".into(), serde_json::Value::String("sell".into()));
        sell.data
            .insert("stage".into(), serde_json::Value::String("exit".into()));
        nodes.push(sell);
    }
    for (rule, enabled) in rules {
        if !enabled {
            continue;
        }
        let risk_id = format!("risk_{rule}");
        let mut node = RuntimeGraphNode {
            id: risk_id.clone(),
            kind: "risk".into(),
            title: format!("{rule} risk"),
            data: serde_json::Map::new(),
        };
        node.data
            .insert("rule".into(), serde_json::Value::String(rule.to_string()));
        nodes.push(node);
        edges.push(RuntimeGraphEdge {
            source: "trigger_bar_close".into(),
            target: risk_id.clone(),
            branch: None,
        });
        edges.push(RuntimeGraphEdge {
            source: risk_id,
            target: "action_sell".into(),
            branch: Some("true".into()),
        });
    }
    build_plan(
        "bar_close".to_string(),
        BTreeMap::new(),
        BTreeMap::new(),
        risk,
        nodes,
        edges,
    )
}

fn sha256_hex(raw: &str) -> String {
    use sha2::{Digest, Sha256};
    hex::encode(Sha256::digest(raw.as_bytes()))
}

/// 고정된 스냅샷이 있으면 SHA-256 을 검증해 YAML 을 돌려준다(없으면 `None`).
/// 해시가 없거나 다르면 fail-closed.
fn verified_snapshot(config: &WatchBotJobConfig) -> Result<Option<&str>, String> {
    let Some(yaml) = config.strategy_snapshot_yaml.as_deref() else {
        // 해시만 남은 반쪽 손상은 레거시(없음)가 아니라 무결성 실패다.
        if config.strategy_snapshot_sha256.is_some() {
            return Err(format!(
                "전략 스냅샷 무결성 검증에 실패했습니다: {}",
                config.strategy_id
            ));
        }
        return Ok(None);
    };
    match config.strategy_snapshot_sha256.as_deref() {
        Some(hash) if hash.eq_ignore_ascii_case(&sha256_hex(yaml)) => Ok(Some(yaml)),
        _ => Err(format!(
            "전략 스냅샷 무결성 검증에 실패했습니다: {}",
            config.strategy_id
        )),
    }
}

/// 작업이 쓰는 전략 원문의 단일 진입점. 스냅샷이 있으면 디스크를 읽지 않는다.
pub(super) fn load_job_strategy_raw(
    state: &EngineState,
    config: &WatchBotJobConfig,
) -> Result<String, String> {
    if let Some(yaml) = verified_snapshot(config)? {
        return Ok(yaml.to_string());
    }
    crate::load_strategy_raw(state, &config.strategy_id).map_err(|err| err.to_string())
}

pub(super) fn load_job_strategy_doc(
    state: &EngineState,
    config: &WatchBotJobConfig,
) -> Result<crate::parser::KisStrategy, String> {
    let raw = load_job_strategy_raw(state, config)?;
    crate::parser::parse_yaml_str(&raw).map_err(|err| err.to_string())
}

/// 디스크에서 새 스냅샷을 고정한다(파일 누락·파싱 실패 시 오류). 빌더 상태 작업은 스냅샷을 비운다.
pub(super) fn capture_strategy_snapshot(
    state: &EngineState,
    config: &mut WatchBotJobConfig,
) -> Result<(), String> {
    if config.builder_state.is_some() || config.strategy_id.trim().is_empty() {
        config.strategy_snapshot_yaml = None;
        config.strategy_snapshot_sha256 = None;
        return Ok(());
    }
    let raw = crate::load_strategy_raw(state, &config.strategy_id).map_err(|err| err.to_string())?;
    crate::parser::parse_yaml_str(&raw).map_err(|err| err.to_string())?;
    config.strategy_snapshot_sha256 = Some(sha256_hex(&raw));
    config.strategy_snapshot_yaml = Some(raw);
    Ok(())
}

/// 기존 스냅샷은 해시를 검증해 보존하고, 없을 때만(레거시) 디스크에서 새로 고정한다.
pub(super) fn preserve_or_capture_strategy_snapshot(
    state: &EngineState,
    config: &mut WatchBotJobConfig,
) -> Result<(), String> {
    if config.builder_state.is_none()
        && !config.strategy_id.trim().is_empty()
        && (config.strategy_snapshot_yaml.is_some() || config.strategy_snapshot_sha256.is_some())
    {
        verified_snapshot(config)?;
        return Ok(());
    }
    capture_strategy_snapshot(state, config)
}

pub(super) fn runtime_from_strategy(doc: &crate::parser::KisStrategy, config: &WatchBotJobConfig) -> Result<ResolvedJobRuntime, String> {
    let (doc, policy) = super::effective_policy::resolve(doc, config)?;
    crate::graph_runtime::model::validate_strategy_risk_configs(&doc)?;
    let execution = strategy::build_strategy_execution(&doc, &config.params)?;
    let (entry, trading, exit) = match execution {
        strategy::StrategyExecution::Graph(mut plan) => {
            plan.risk.policy = policy;
            return Ok(ResolvedJobRuntime::Graph(plan));
        }
        strategy::StrategyExecution::Legacy { entry, trading, exit } => (entry, trading, exit),
    };
    crate::graph_runtime::model::validate_strategy_risk_configs(&doc)?;
    let mut risk = crate::graph_runtime::model::collect_strategy_risk_settings(&doc)?;
    risk.policy = policy;
    Ok(ResolvedJobRuntime::Legacy {
        entry, trading, exit, risk,
        position_sizing: crate::graph_runtime::model::validate_position_sizing(&doc)?,
    })
}

impl ResolvedJobRuntime {
    pub(super) fn risk(&self) -> &crate::graph_runtime::model::RuntimeRiskSettings {
        match self { Self::Graph(plan) => &plan.risk, Self::Legacy { risk, .. } => risk }
    }
    pub(super) fn position_sizing(&self) -> Option<crate::graph_runtime::model::PositionSizingRule> {
        match self { Self::Graph(plan) => plan.position_sizing, Self::Legacy { position_sizing, .. } => *position_sizing }
    }
}

// Activation has no per-symbol history yet. Keep parameter validation here;
// history::context enforces actual closed-bar counts on every evaluation.
pub(super) fn validate_moving_average_periods(
    state: &EngineState,
    config: &WatchBotJobConfig,
) -> Result<(), String> {
    if let ResolvedJobRuntime::Graph(plan) = resolve_job_runtime(state, config)? {
        crate::graph_runtime::model::validate_daily_moving_average_periods(
            &plan,
            &config.signal_timeframe,
        )?;
    }
    Ok(())
}

/// Save/create/start-time refusal of minute strategies whose indicators cannot
/// be reproduced from a bounded input window (BT #108 rule table). Deliberately
/// NOT part of `validate_session_activation`: restart bootstrap must not switch
/// off a job that is already running (its holdings keep their protection loop);
/// the evaluation cycle blocks only new entries through `runtime_minimum`.
pub(super) fn validate_minute_reproducibility_activation(
    state: &EngineState,
    config: &WatchBotJobConfig,
) -> Result<(), String> {
    if crate::candle_time::minute_ncnt(&config.signal_timeframe).is_none() {
        // Daily strategies may still carry minute auxiliary series.
        if !matches!(resolve_job_runtime(state, config)?, ResolvedJobRuntime::Graph(_)) {
            return Ok(());
        }
    }
    let session = config.market_session.as_deref().unwrap_or_default();
    let (market, venue) = match super::history::minute_line_for_session(session) {
        crate::c1_preparation::requirements::MinuteLine::Us => ("us", None),
        _ => ("kr", Some(session)),
    };
    let interval = config.signal_timeframe.as_str();
    let runtime = resolve_job_runtime(state, config)?;
    match &runtime {
        ResolvedJobRuntime::Graph(plan) => crate::c1_preparation::preparation::validate_minute_reproducibility(
            interval, market, venue, [None, None], Some(plan),
        )?,
        ResolvedJobRuntime::Legacy { entry, trading, exit, .. } => {
            crate::c1_preparation::preparation::validate_minute_reproducibility(
                interval, market, venue, [entry.as_ref(), trading.as_ref()], None,
            )?;
            crate::c1_preparation::preparation::validate_minute_reproducibility(
                interval, market, venue, [exit.as_ref(), None], None,
            )?;
        }
    }
    // The rule table's bars are only part of what a cycle asks for: the run-time minimum
    // adds the indicator's own warmup, and the history store keeps `MAX_BARS` minute bars.
    // Compute exactly the numbers the cycle will use so save/start refuse what it would
    // refuse on every cycle (e.g. `ema(240)`: table 1932, run-time 2049+).
    let limit = crate::history_cache::MAX_BARS;
    let too_many = |what: &str, bars: usize| {
        format!(
            "MINUTE_REPRODUCIBILITY: {what}에 필요한 분봉이 {bars}개로 보관 상한 {limit}개를 넘습니다. 기간을 줄이거나 지표 설정을 낮추세요."
        )
    };
    if crate::candle_time::minute_ncnt(interval).is_some() {
        let bars = super::history::runtime_minimum(&runtime, config)?;
        if bars > limit {
            return Err(too_many("전략", bars));
        }
    }
    if let ResolvedJobRuntime::Graph(plan) = &runtime {
        let line = super::history::minute_line_for_session(session);
        for series in crate::graph_runtime::model::collect_indicator_series_refs(plan, interval) {
            if crate::candle_time::minute_ncnt(&series.timeframe).is_none()
                || (series.target == "self" && series.timeframe == interval)
            {
                continue;
            }
            let bars = super::history::graph_minimum_line(plan, interval, &series.target, &series.timeframe, line)?;
            if bars > limit {
                return Err(too_many(&format!("보조 시리즈 {}@{}", series.target, series.timeframe), bars));
            }
        }
    }
    Ok(())
}

/// Disabled jobs remain editable. This gate is called only at activation/run
/// boundaries, where dry-run cannot synthesize native quote or fill events.
pub(super) fn validate_dry_run_live_only_activation(
    state: &EngineState,
    config: &WatchBotJobConfig,
) -> Result<(), String> {
    if !config.dry_run {
        return Ok(());
    }
    let ResolvedJobRuntime::Graph(plan) = resolve_job_runtime(state, config)? else {
        return Ok(());
    };
    if crate::graph_runtime::model::live_only_entry_triggers(&plan).is_empty() {
        return Ok(());
    }
    Err(crate::graph_runtime::model::LIVE_ONLY_SIMULATION_BLOCK_REASON.to_string())
}

/// Validate N2's persisted axis and the selected-market local trigger bounds at
/// activation. Trigger overrides cannot change the axis or land in an internal
/// no-trade gap; malformed values are errors rather than silent defaults.
pub(super) fn validate_session_activation(
    state: &EngineState,
    config: &WatchBotJobConfig,
) -> Result<(), String> {
    let definition = super::market::validate_config_market_session(config)?;
    for value in [
        config.entry_allowed_after_hhmm.as_deref(),
        config.entry_allowed_before_hhmm.as_deref(),
        config.force_exit_at_hhmm.as_deref(),
    ]
    .into_iter()
    .flatten()
    {
        definition.validate_override(value)?;
    }
    let runtime = resolve_job_runtime(state, config)?;
    let policy = &runtime.risk().policy;
    for minutes in [policy.entry_after, policy.entry_before, policy.force_exit].into_iter().flatten() {
        definition.validate_override(&format!("{:02}:{:02}", minutes / 60, minutes % 60))?;
    }
    let ResolvedJobRuntime::Graph(plan) = runtime else {
        return Ok(());
    };
    for entrypoint in &plan.entrypoints {
        if !matches!(
            entrypoint.trigger.as_str(),
            "session_open" | "session_close"
        ) {
            continue;
        }
        let Some(node) = plan.nodes.get(&entrypoint.id) else {
            tracing::warn!(entrypoint = %entrypoint.id, "session trigger node missing");
            return Err("전략 구성 오류: 장 시작·장 마감 평가 시점의 시작 단계가 없습니다".to_string());
        };
        let field = if entrypoint.trigger == "session_open" {
            "open"
        } else {
            "close"
        };
        if let Some(value) = node
            .data
            .get(field)
            .and_then(serde_json::Value::as_str)
            .map(str::trim)
            .filter(|value| !value.is_empty())
        {
            definition.validate_override(value)?;
        }
    }
    Ok(())
}

/// Resolve benchmark identity/session at activation. Data health, minimum bars
/// and timestamp intersections gate entry in history::context on each cycle;
/// history outages must never disable the job's realtime protection loop.
pub(super) fn benchmark_capability_snapshot(
    state: &EngineState,
    config: &WatchBotJobConfig,
) -> Result<BTreeMap<String, String>, String> {
    let ResolvedJobRuntime::Graph(plan) = resolve_job_runtime(state, config)? else {
        return Ok(BTreeMap::new());
    };
    // #138 Slice C: investor-flow indicators are KR-only. Refuse activation for a
    // US (or unresolvable) symbol; data presence/freshness is judged per evaluation.
    if crate::graph_runtime::model::plan_uses_investor_flow(&plan) {
        for stock in &config.stocks {
            if stock.code.trim_start().starts_with('@') {
                return Err(format!(
                    "투자자 수급 지표는 유니버스 티커 {}에 쓸 수 없습니다 — 국내 종목을 직접 지정하세요",
                    stock.code
                ));
            }
            let market = super::history::eval_market_for_symbol(&stock.code)?;
            super::history::validate_investor_flow_market(market.is_us())?;
        }
    }
    let requests = crate::graph_runtime::model::collect_runtime_benchmark_requests(
        &plan,
        &config.signal_timeframe,
    );
    if requests.is_empty() {
        return Ok(BTreeMap::new());
    }
    let mut snapshot = BTreeMap::new();
    for stock in &config.stocks {
        if stock.code.trim_start().starts_with('@') {
            return Err(format!(
                "베타·알파 지표는 유니버스 티커 {}에 쓸 수 없습니다 — 종목을 직접 지정하세요",
                stock.code
            ));
        }
        let market =
            crate::series_fetch::benchmark_market_for_symbol(&state.data_root, &stock.code)?;
        for request in &requests {
            crate::series_fetch::validate_benchmark_session(
                market,
                &request.timeframe,
                config.market_session.as_deref(),
            )?;
            let resolved = crate::graph_runtime::model::resolve_runtime_benchmark_target(
                &request.requested_target,
                market,
            )?;
            // Cache health/depth is checked on every evaluation. A transient
            // history failure must not stop a held job's quote-only protection
            // or require a manual restart before the next healthy evaluation.
            snapshot.insert(format!("{}/{}", stock.code, request.node_id), resolved);
        }
    }
    Ok(snapshot)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn apply_order_size_resolves_fraction_and_quantity_against_base() {
        let base = 1000;
        let cap = 1000;
        // Full ignores the directive and takes the whole cap.
        let holding = 800;
        assert_eq!(
            apply_order_size(GraphOrderSize::Full, base, cap, holding),
            1000
        );
        // 30% of the episode base.
        assert_eq!(
            apply_order_size(GraphOrderSize::Fraction(0.3), base, cap, holding),
            300
        );
        // 25% of the current holding.
        assert_eq!(
            apply_order_size(GraphOrderSize::HoldingFraction(0.25), base, cap, holding),
            200
        );
        // Absolute quantity, capped at what is available.
        assert_eq!(
            apply_order_size(GraphOrderSize::Quantity(250), base, cap, holding),
            250
        );
        assert_eq!(
            apply_order_size(GraphOrderSize::Quantity(5000), base, cap, holding),
            1000
        );
        // A tiny fraction still moves at least one share.
        assert_eq!(
            apply_order_size(GraphOrderSize::Fraction(0.0001), base, cap, holding),
            1
        );
        // Nothing to trade.
        assert_eq!(
            apply_order_size(GraphOrderSize::Fraction(0.5), base, 0, holding),
            0
        );
    }

    #[test]
    fn holding_pct_sell_sizes_against_current_holding_after_scale_in() {
        let config: WatchBotJobConfig = serde_json::from_value(serde_json::json!({
            "id": "holding-pct",
            "name": "holding-pct",
            "strategy_name": "strategy",
            "dry_run": true,
            "auto_sell": true,
            "sell_sizing_basis": "holding_pct",
            "sell_sizing_value": 50.0
        }))
        .unwrap();
        let decision = desired_order_for_signal(
            &config,
            None,
            &Action::Sell,
            20,
            0,
            None,
            GraphOrderSize::Full,
            Some(10),
            false,
            0,
            WatchBotMoney::KRW,
        );
        let OrderDecision::Ready { side: Side::Sell, quantity, .. } = decision else {
            panic!("expected SELL ready");
        };
        assert_eq!(quantity, 10, "50% of current holding (20), not first entry (10)");
    }

    #[test]
    fn sell_signal_without_job_owned_quantity_produces_no_order() {
        let config: WatchBotJobConfig = serde_json::from_value(serde_json::json!({
            "id": "dry-zero",
            "name": "dry-zero",
            "strategy_name": "strategy",
            "dry_run": true,
            "auto_sell": true
        }))
        .unwrap();
        let sizing = PositionSizingSnapshot {
            basis: "virtual_cash".to_string(),
            holding_eval_amount: 0,
            holding_purchase_amount: 0,
            holding_basis_amount: 0,
            total_basis_amount: 1_000_000,
            available_cash: 1_000_000,
            holding_ratio_pct: Some(0.0),
            estimated_unit_amount: 70_000,
        };
        assert!(matches!(
            desired_order_for_signal(
                &config,
                None,
                &Action::Sell,
                0,
                0,
                Some(&sizing),
                GraphOrderSize::Full,
                None,
                false,
                0,
                WatchBotMoney::KRW,
            ),
            OrderDecision::None
        ));
    }

}

#[cfg(test)]
#[path = "u36_preflight_tests.rs"]
mod u36_preflight_tests;
