use crate::{
    candle::Candle,
    graph_runtime::{
        interpreter::{
            build_replay_indicator_cache_with_visibility,
            evaluate_graph_plan_with_prepared_cache_and_session, evaluate_graph_plan_with_visibility_and_session, GraphOrderSize, ReplayAlignment,
            RuntimeGraphSignal,
        },
        model::{RuntimeGraphPlan, RuntimeSeriesContext},
        state::{
            apply_graph_state_updates, seed_graph_state_defaults, sync_builtin_state_from_fill,
            sync_builtin_state_from_price, STATE_POSITION_STATE,
        },
    },
    kis_rest::Side,
    strategy::Action,
    watch_bot::WatchBotStockRuntime,
};

#[derive(Debug, Clone)]
pub struct ExecutePreviewOutcome {
    pub action: Action,
    pub reason: String,
    pub replayed_bars: usize,
    pub simulated_orders: usize,
    pub position_open: bool,
    pub position_state: Option<String>,
    pub forming_warning: Option<&'static str>,
}

fn apply_execute_fill(
    row: &mut WatchBotStockRuntime,
    signal: &RuntimeGraphSignal,
    close: f64,
) -> bool {
    match signal.action {
        Action::Buy if row.strategy_qty.unwrap_or_default() == 0 && close > 0.0 => {
            let previous_qty = row.strategy_qty.unwrap_or_default();
            row.strategy_qty = Some(1);
            row.strategy_cost_amount = Some(close.round().max(0.0) as u64);
            row.strategy_avg_entry_price = Some(close);
            row.strategy_peak_price = Some(
                row.strategy_peak_price
                    .map(|value| value.max(close))
                    .unwrap_or(close),
            );
            row.strategy_trough_price = Some(
                row.strategy_trough_price
                    .map(|value| value.min(close))
                    .unwrap_or(close),
            );
            sync_builtin_state_from_fill(row, Side::Buy, previous_qty, close);
            apply_graph_state_updates(row, &signal.post_fill_state_updates);
            true
        }
        Action::Sell if row.strategy_qty.unwrap_or_default() > 0 && close > 0.0 => {
            let previous_qty = row.strategy_qty.unwrap_or_default();
            row.strategy_qty = Some(0);
            row.strategy_cost_amount = Some(0);
            row.strategy_avg_entry_price = None;
            row.strategy_peak_price = None;
            row.strategy_trough_price = None;
            sync_builtin_state_from_fill(row, Side::Sell, previous_qty, close);
            apply_graph_state_updates(row, &signal.post_fill_state_updates);
            true
        }
        _ => false,
    }
}

#[cfg(test)]
pub fn replay_execute_preview_with_context(
    plan: &RuntimeGraphPlan,
    symbol: &str,
    candles: &[Candle],
    series_context: Option<&RuntimeSeriesContext>,
) -> Result<ExecutePreviewOutcome, String> {
    replay_execute_preview_with_visibility(plan, symbol, candles, series_context, None, None)
}

/// Selected-session replay of a US stock minute strategy: every bar is evaluated with
/// the session context of its own completion time (WTS #125 B3).
#[derive(Clone, Copy, Debug)]
pub(crate) struct ReplaySessionConfig<'a> {
    pub data_root: &'a str,
    pub market_session: &'a str,
    pub timeframe_minutes: u32,
    /// Bars follow the US chronological pre/regular/after line (`"all"` key).
    pub chronological: bool,
}

// Production calls `replay_execute_preview_with_session`; this thin form is the test entry point.
#[cfg(test)]
pub(crate) fn replay_execute_preview_with_visibility(
    plan: &RuntimeGraphPlan,
    symbol: &str,
    candles: &[Candle],
    series_context: Option<&RuntimeSeriesContext>,
    visibility: Option<(&[Candle], &RuntimeSeriesContext)>,
    forming: Option<&crate::watch_bot::history::PreviewFormingRows>,
) -> Result<ExecutePreviewOutcome, String> {
    replay_execute_preview_with_session(plan, symbol, candles, series_context, visibility, forming, None)
}

pub(crate) fn replay_execute_preview_with_session(
    plan: &RuntimeGraphPlan,
    symbol: &str,
    candles: &[Candle],
    series_context: Option<&RuntimeSeriesContext>,
    visibility: Option<(&[Candle], &RuntimeSeriesContext)>,
    forming: Option<&crate::watch_bot::history::PreviewFormingRows>,
    replay_session: Option<ReplaySessionConfig<'_>>,
) -> Result<ExecutePreviewOutcome, String> {
    let mut row = WatchBotStockRuntime {
        code: symbol.to_string(),
        name: symbol.to_string(),
        strategy_qty: Some(0),
        ..WatchBotStockRuntime::default()
    };
    seed_graph_state_defaults(&mut row, &plan.state_defaults);

    let hold = || RuntimeGraphSignal {
        action: Action::Hold,
        size: GraphOrderSize::Full,
        position_adjustment: false,
        protective_risk_exit: false,
        reason: "신호 없음".to_string(),
        immediate_state_updates: Default::default(),
        post_fill_state_updates: Default::default(),
    };
    let mut last_signal = hold();
    let mut forming_warning = None;
    let forming_refs = visibility.map(|(_, context)| {
        crate::watch_bot::history::forming_references(plan, &context.base_timeframe)
    }).unwrap_or_default();
    let mut simulated_orders = 0_usize;
    // Every prefix-stable indicator series is computed once over the
    // full candle range up front; only prefix-dependent aliases (divergence
    // family and bounded benchmarks) are recomputed per bar. See `build_replay_indicator_cache` for the
    // per-indicator identity proof (bar i still only observes data <= i).
    let mut indicator_cache = build_replay_indicator_cache_with_visibility(
        plan, candles, series_context, visibility.map(|(base, context)| ReplayAlignment { context, base, output: base }),
    );

    for index in 0..candles.len() {
        let candle = candles[index];
        let close = candle.close.max(0.0);
        let history = &candles[..=index];
        if row.strategy_qty.unwrap_or_default() > 0 {
            row.strategy_peak_price = Some(
                row.strategy_peak_price
                    .map(|value| value.max(close))
                    .unwrap_or(close),
            );
            row.strategy_trough_price = Some(
                row.strategy_trough_price
                    .map(|value| value.min(close))
                    .unwrap_or(close),
            );
            sync_builtin_state_from_price(&mut row, Some(close));
        } else {
            sync_builtin_state_from_price(&mut row, None);
        }

        // B3: the selected-session context of this bar's completion. The calendar is
        // the live read-only official calendar; boundary evidence is the bar itself.
        let session_context = match replay_session {
            Some(config) => {
                let bar_end = if config.chronological {
                    crate::us_minute::chronological_minute_end(candle.ts, config.timeframe_minutes)
                } else {
                    candle.ts + i64::from(config.timeframe_minutes) * 60
                };
                let context = crate::session_evaluation::SessionEvaluationContext::for_replay(
                    config.data_root, config.market_session, bar_end, candle.ts, config.timeframe_minutes,
                )?
                .scoped("preview", symbol);
                Some(context)
            }
            None => None,
        };
        let mut signal = if let (Some(original), Some((decisions, visible))) = (series_context, visibility) {
            let decisions = &decisions[..=index];
            if !forming_refs.is_empty() {
                let partials = forming_refs.iter().map(|reference| {
                    Some((reference, forming?.get(reference)?.get(index)?.as_ref()?))
                }).collect::<Option<Vec<_>>>();
                let Some(partials) = partials else {
                    let warning = "과거 형성 봉을 재현할 하위 봉이 없습니다";
                    forming_warning = Some(warning);
                    last_signal = hold();
                    last_signal.reason = warning.into();
                    continue;
                };
                evaluate_forming_preview(plan, &row, history, decisions, original, visible, &partials, session_context.as_ref())?
            } else {
                let cache = indicator_cache.for_visible_prefix(
                    plan, history, Some(original), Some(ReplayAlignment { context: visible, base: decisions, output: decisions }),
                );
                evaluate_graph_plan_with_visibility_and_session(
                    plan, &row, decisions, (history, original), visible, cache, session_context.as_ref(),
                )?
            }
        } else {
            evaluate_graph_plan_with_prepared_cache_and_session(
                plan, &row, history, series_context, &std::collections::BTreeMap::new(),
                indicator_cache.for_prefix(plan, history, series_context), session_context.as_ref(),
            )?
        };
        if let (Some(config), Some(context)) = (replay_session, &session_context) {
            if matches!(signal.action, Action::Buy) {
                // Same entry gate as the live minute evaluation: official calendar and the
                // selected session window. The daytime selection has no chronological
                // input, so it never admits a new entry (matches the live order guard).
                let blocked = if config.market_session == crate::us_session::DAYTIME {
                    Some("주간거래 시간 · 시간순 분봉 입력 없음".to_string())
                } else {
                    context.entry_allowed_for_intraday_evaluation(true).err()
                };
                if let Some(reason) = blocked {
                    signal.action = Action::Hold;
                    signal.position_adjustment = false;
                    signal.post_fill_state_updates = Default::default();
                    signal.reason = format!("선택 세션 진입 불가 · {reason}");
                }
            }
        }
        if !signal.immediate_state_updates.is_empty() {
            apply_graph_state_updates(&mut row, &signal.immediate_state_updates);
        }
        if apply_execute_fill(&mut row, &signal, close) {
            simulated_orders += 1;
        }
        last_signal = signal;
    }

    let position_state = row
        .graph_state
        .get(STATE_POSITION_STATE)
        .and_then(|value| value.as_str())
        .map(ToOwned::to_owned);
    Ok(ExecutePreviewOutcome {
        action: last_signal.action,
        reason: last_signal.reason,
        replayed_bars: candles.len(),
        simulated_orders,
        position_open: row.strategy_qty.unwrap_or_default() > 0,
        position_state,
        forming_warning,
    })
}

#[allow(clippy::too_many_arguments)] // the forming evaluation plus the bar's session context
fn evaluate_forming_preview(
    plan: &RuntimeGraphPlan, row: &WatchBotStockRuntime, history: &[Candle], decisions: &[Candle],
    original: &RuntimeSeriesContext, visible: &RuntimeSeriesContext,
    partials: &[(&super::model::RuntimeSeriesRef, &Candle)],
    session_context: Option<&crate::session_evaluation::SessionEvaluationContext>,
) -> Result<RuntimeGraphSignal, String> {
    let mut original = original.clone();
    let mut visible = visible.clone();
    let mut history = history.to_vec();
    let mut decisions = decisions.to_vec();
    let at = decisions.last().expect("preview decision prefix").ts;
    let primary = super::model::RuntimeSeriesRef::new("self", &original.base_timeframe);
    let mut aligned;
    let plan = if let Some((_, partial)) = partials.iter().find(|(reference, _)| **reference == primary) {
        aligned = plan.clone();
        let closed = history.len();
        history.push(**partial);
        decisions.push(Candle { ts: at, ..**partial });
        crate::watch_bot::history::align_primary_condition_cursors(&mut aligned, &original.base_timeframe, &history, closed);
        &aligned
    } else { plan };
    for &(reference, partial) in partials.iter().filter(|(reference, _)| **reference != primary) {
        let axis = visible.series.entry(reference.clone()).or_default();
        axis.truncate(axis.partition_point(|bar| bar.ts <= at));
        let values = original.series.entry(reference.clone()).or_default();
        values.truncate(axis.len());
        values.push(*partial);
        axis.push(Candle { ts: at, ..*partial });
    }
    let alignment = ReplayAlignment { context: &visible, base: &decisions, output: &decisions };
    let mut cache = build_replay_indicator_cache_with_visibility(plan, &history, Some(&original), Some(alignment));
    let cache = cache.for_visible_prefix(plan, &history, Some(&original), Some(alignment));
    evaluate_graph_plan_with_visibility_and_session(plan, row, &decisions, (&history, &original), &visible, cache, session_context)
}

#[cfg(test)]
pub fn replay_execute_preview(
    plan: &RuntimeGraphPlan,
    symbol: &str,
    candles: &[Candle],
) -> Result<ExecutePreviewOutcome, String> {
    replay_execute_preview_with_context(plan, symbol, candles, None)
}

#[cfg(test)]
mod tests {
    use serde_json::{Map, Value};

    use super::*;
    use crate::graph_runtime::interpreter::{build_replay_indicator_cache, evaluate_graph_plan_with_prepared_cache};
    use crate::graph_runtime::model::{build_plan, RuntimeGraphEdge, RuntimeGraphNode};

    fn sample_candle(ts: i64, close: f64) -> Candle {
        Candle {
            ts,
            open: close,
            high: close,
            low: close,
            close,
            volume: 1.0,
        }
    }

    #[test]
    fn replay_preview_tracks_stateful_entry_and_exit() {
        let plan = build_plan(
            "bar_close".to_string(),
            Default::default(),
            Default::default(),
            Default::default(),
            vec![
                RuntimeGraphNode {
                    id: "trigger".to_string(),
                    kind: "trigger".to_string(),
                    title: "bar_close".to_string(),
                    data: Map::from_iter([(
                        "trigger".to_string(),
                        Value::String("bar_close".to_string()),
                    )]),
                },
                RuntimeGraphNode {
                    id: "flat_gate".to_string(),
                    kind: "condition".to_string(),
                    title: "flat".to_string(),
                    data: Map::from_iter([
                        ("mode".to_string(), Value::String("expression".to_string())),
                        (
                            "expression".to_string(),
                            Value::String("state.position_state == \"flat\"".to_string()),
                        ),
                    ]),
                },
                RuntimeGraphNode {
                    id: "buy".to_string(),
                    kind: "action".to_string(),
                    title: "buy".to_string(),
                    data: Map::from_iter([("action".to_string(), Value::String("buy".to_string()))]),
                },
                RuntimeGraphNode {
                    id: "exit_gate".to_string(),
                    kind: "condition".to_string(),
                    title: "pullback".to_string(),
                    data: Map::from_iter([
                        ("mode".to_string(), Value::String("expression".to_string())),
                        (
                            "expression".to_string(),
                            Value::String(
                                "state.position_state == \"in_position\" && close <= state.highest_since_entry * 0.95"
                                    .to_string(),
                            ),
                        ),
                    ]),
                },
                RuntimeGraphNode {
                    id: "sell".to_string(),
                    kind: "action".to_string(),
                    title: "sell".to_string(),
                    data: Map::from_iter([("action".to_string(), Value::String("sell".to_string()))]),
                },
            ],
            vec![
                RuntimeGraphEdge {
                    source: "trigger".to_string(),
                    target: "flat_gate".to_string(),
                    branch: None,
                },
                RuntimeGraphEdge {
                    source: "flat_gate".to_string(),
                    target: "buy".to_string(),
                    branch: Some("true".to_string()),
                },
                RuntimeGraphEdge {
                    source: "trigger".to_string(),
                    target: "exit_gate".to_string(),
                    branch: None,
                },
                RuntimeGraphEdge {
                    source: "exit_gate".to_string(),
                    target: "sell".to_string(),
                    branch: Some("true".to_string()),
                },
            ],
        )
        .expect("plan");

        let candles = vec![
            sample_candle(1, 100.0),
            sample_candle(2, 110.0),
            sample_candle(3, 103.0),
        ];
        let preview = replay_execute_preview(&plan, "005930", &candles).expect("preview");

        assert!(matches!(preview.action, Action::Sell));
        assert_eq!(preview.simulated_orders, 2);
        assert!(!preview.position_open);
        assert_eq!(preview.position_state.as_deref(), Some("flat"));
    }

    /// Identity proof for the replay precompute at the SIGNAL level: replaying an
    /// indicator-driven strategy through the new prepared-cache path must produce,
    /// bar for bar, exactly the signals of the legacy path (per-prefix
    /// `evaluate_graph_plan_with_context`, i.e. rebuilding the indicator cache
    /// from the growing prefix on every bar).
    #[test]
    fn replay_preview_matches_legacy_per_prefix_evaluation() {
        use serde_json::json;
        use std::collections::BTreeMap;

        let indicator =
            |id: &str, alias: &str, indicator_id: &str, params: Vec<(&str, serde_json::Value)>| {
                let mut data = Map::from_iter([
                    ("alias".to_string(), Value::String(alias.to_string())),
                    (
                        "indicator_id".to_string(),
                        Value::String(indicator_id.to_string()),
                    ),
                ]);
                data.insert(
                    "params".to_string(),
                    Value::Object(Map::from_iter(
                        params.into_iter().map(|(k, v)| (k.to_string(), v)),
                    )),
                );
                RuntimeGraphNode {
                    id: id.to_string(),
                    kind: "indicator".to_string(),
                    title: alias.to_string(),
                    data,
                }
            };
        let nodes = vec![
            RuntimeGraphNode {
                id: "trigger".to_string(),
                kind: "trigger".to_string(),
                title: "bar_close".to_string(),
                data: Map::from_iter([(
                    "trigger".to_string(),
                    Value::String("bar_close".to_string()),
                )]),
            },
            // Prefix-stable indicators (precomputed once by the fast path) ...
            indicator("n_sma", "sma5", "sma", vec![("period", json!(5))]),
            indicator("n_ema", "ema3", "ema", vec![("period", json!(3))]),
            // ... and a prefix-dependent one (recomputed per prefix by the fast path).
            indicator(
                "n_div",
                "div_bull",
                "rsi_divergence_bull",
                vec![
                    ("period", json!(3)),
                    ("pivot_span", json!(1)),
                    ("lookback_bars", json!(8)),
                ],
            ),
            RuntimeGraphNode {
                id: "flat_gate".to_string(),
                kind: "condition".to_string(),
                title: "flat".to_string(),
                data: Map::from_iter([
                    ("mode".to_string(), Value::String("expression".to_string())),
                    (
                        "expression".to_string(),
                        Value::String("state.position_state == \"flat\"".to_string()),
                    ),
                ]),
            },
            // Operand condition reading the indicator cache: close crosses above sma5.
            RuntimeGraphNode {
                id: "cross_cond".to_string(),
                kind: "condition".to_string(),
                title: "cross".to_string(),
                data: Map::from_iter([
                    ("left_type".to_string(), Value::String("price".to_string())),
                    (
                        "left_price_field".to_string(),
                        Value::String("close".to_string()),
                    ),
                    (
                        "operator".to_string(),
                        Value::String("cross_above".to_string()),
                    ),
                    (
                        "right_type".to_string(),
                        Value::String("indicator".to_string()),
                    ),
                    (
                        "right_indicator_alias".to_string(),
                        Value::String("sma5".to_string()),
                    ),
                ]),
            },
            // Chained gate on the prefix-dependent alias: div_bull < 0.5.
            RuntimeGraphNode {
                id: "div_cond".to_string(),
                kind: "condition".to_string(),
                title: "no divergence".to_string(),
                data: Map::from_iter([
                    (
                        "left_type".to_string(),
                        Value::String("indicator".to_string()),
                    ),
                    (
                        "left_indicator_alias".to_string(),
                        Value::String("div_bull".to_string()),
                    ),
                    (
                        "operator".to_string(),
                        Value::String("less_than".to_string()),
                    ),
                    ("right_type".to_string(), Value::String("value".to_string())),
                    ("right_value".to_string(), Value::from(0.5)),
                ]),
            },
            RuntimeGraphNode {
                id: "buy".to_string(),
                kind: "action".to_string(),
                title: "buy".to_string(),
                data: Map::from_iter([("action".to_string(), Value::String("buy".to_string()))]),
            },
            // Exit via expression reading the ema3 alias from the cache.
            RuntimeGraphNode {
                id: "exit_gate".to_string(),
                kind: "condition".to_string(),
                title: "exit".to_string(),
                data: Map::from_iter([
                    ("mode".to_string(), Value::String("expression".to_string())),
                    (
                        "expression".to_string(),
                        Value::String(
                            "state.position_state == \"in_position\" && close < ema3".to_string(),
                        ),
                    ),
                ]),
            },
            RuntimeGraphNode {
                id: "sell".to_string(),
                kind: "action".to_string(),
                title: "sell".to_string(),
                data: Map::from_iter([("action".to_string(), Value::String("sell".to_string()))]),
            },
        ];
        let edge = |source: &str, target: &str, branch: Option<&str>| RuntimeGraphEdge {
            source: source.to_string(),
            target: target.to_string(),
            branch: branch.map(str::to_string),
        };
        let plan = build_plan(
            "bar_close".to_string(),
            Default::default(),
            Default::default(),
            Default::default(),
            nodes,
            vec![
                edge("trigger", "flat_gate", None),
                edge("flat_gate", "cross_cond", Some("true")),
                edge("cross_cond", "div_cond", Some("true")),
                edge("div_cond", "buy", Some("true")),
                edge("trigger", "exit_gate", None),
                edge("exit_gate", "sell", Some("true")),
            ],
        )
        .expect("plan");

        // Enough movement for two full entry/exit cycles.
        let closes = [
            100.0, 99.0, 98.0, 97.0, 96.0, 95.0, 94.0, 100.0, 103.0, 106.0, 104.0, 96.0, 95.0,
            94.0, 101.0, 105.0, 107.0, 106.0, 96.0, 95.0,
        ];
        let candles: Vec<Candle> = closes
            .iter()
            .enumerate()
            .map(|(i, close)| sample_candle(i as i64 + 1, *close))
            .collect();

        // Legacy per-prefix replay (the pre-optimization behaviour), tracing every
        // per-bar signal.
        let mut row = WatchBotStockRuntime {
            code: "TEST".to_string(),
            name: "TEST".to_string(),
            strategy_qty: Some(0),
            ..WatchBotStockRuntime::default()
        };
        seed_graph_state_defaults(&mut row, &plan.state_defaults);
        let mut legacy_orders = 0usize;
        let mut legacy_trace = Vec::new();
        for index in 0..candles.len() {
            let close = candles[index].close.max(0.0);
            let history = &candles[..=index];
            if row.strategy_qty.unwrap_or_default() > 0 {
                row.strategy_peak_price = Some(
                    row.strategy_peak_price
                        .map(|value| value.max(close))
                        .unwrap_or(close),
                );
                row.strategy_trough_price = Some(
                    row.strategy_trough_price
                        .map(|value| value.min(close))
                        .unwrap_or(close),
                );
                sync_builtin_state_from_price(&mut row, Some(close));
            } else {
                sync_builtin_state_from_price(&mut row, None);
            }
            let signal = crate::graph_runtime::interpreter::evaluate_graph_plan_with_context(
                &plan,
                &row,
                history,
                None,
                &BTreeMap::new(),
            )
            .expect("legacy signal");
            if !signal.immediate_state_updates.is_empty() {
                apply_graph_state_updates(&mut row, &signal.immediate_state_updates);
            }
            let filled = apply_execute_fill(&mut row, &signal, close);
            if filled {
                legacy_orders += 1;
            }
            legacy_trace.push((
                format!("{:?}", signal.action),
                signal.reason.clone(),
                signal.immediate_state_updates.clone(),
                signal.post_fill_state_updates.clone(),
                filled,
            ));
        }
        let legacy_position_state = row
            .graph_state
            .get(STATE_POSITION_STATE)
            .and_then(|value| value.as_str())
            .map(ToOwned::to_owned);
        // The scenario must actually trade (two entries + two exits).
        assert_eq!(legacy_orders, 4, "scenario should trade two round trips");

        // Fast path, traced bar-by-bar through the same loop.
        let mut fast_row = WatchBotStockRuntime {
            code: "TEST".to_string(),
            name: "TEST".to_string(),
            strategy_qty: Some(0),
            ..WatchBotStockRuntime::default()
        };
        seed_graph_state_defaults(&mut fast_row, &plan.state_defaults);
        let mut fast_trace = Vec::new();
        let mut indicator_cache = build_replay_indicator_cache(&plan, &candles, None);
        for index in 0..candles.len() {
            let close = candles[index].close.max(0.0);
            let history = &candles[..=index];
            if fast_row.strategy_qty.unwrap_or_default() > 0 {
                fast_row.strategy_peak_price = Some(
                    fast_row
                        .strategy_peak_price
                        .map(|value| value.max(close))
                        .unwrap_or(close),
                );
                fast_row.strategy_trough_price = Some(
                    fast_row
                        .strategy_trough_price
                        .map(|value| value.min(close))
                        .unwrap_or(close),
                );
                sync_builtin_state_from_price(&mut fast_row, Some(close));
            } else {
                sync_builtin_state_from_price(&mut fast_row, None);
            }
            let signal = evaluate_graph_plan_with_prepared_cache(
                &plan,
                &fast_row,
                history,
                None,
                &BTreeMap::new(),
                indicator_cache.for_prefix(&plan, history, None),
            )
            .expect("fast signal");
            if !signal.immediate_state_updates.is_empty() {
                apply_graph_state_updates(&mut fast_row, &signal.immediate_state_updates);
            }
            let filled = apply_execute_fill(&mut fast_row, &signal, close);
            fast_trace.push((
                format!("{:?}", signal.action),
                signal.reason.clone(),
                signal.immediate_state_updates.clone(),
                signal.post_fill_state_updates.clone(),
                filled,
            ));
        }
        assert_eq!(
            fast_trace, legacy_trace,
            "per-bar signals must be identical between the precomputed replay and the legacy per-prefix replay"
        );

        // And the public entry point (which uses the fast path internally) must
        // agree with the legacy outcome.
        let preview = replay_execute_preview(&plan, "TEST", &candles).expect("preview");
        assert_eq!(preview.replayed_bars, candles.len());
        assert_eq!(preview.simulated_orders, legacy_orders);
        assert_eq!(
            preview.position_open,
            row.strategy_qty.unwrap_or_default() > 0
        );
        assert_eq!(preview.position_state, legacy_position_state);
        let (last_action, last_reason, ..) = legacy_trace.last().expect("trace");
        assert_eq!(&format!("{:?}", preview.action), last_action);
        assert_eq!(&preview.reason, last_reason);
    }

    // ---- WTS #125 B3 / N-c: selected-session replay of US chronological minute bars ----

    fn us_calendar_root(open: &[&str], closed: &[&str]) -> crate::test_temp::TestTempDir {
        let dir = crate::test_temp::TestTempDir::new("w125-replay");
        let day = |d: &str| chrono::NaiveDate::parse_from_str(d, "%Y-%m-%d").unwrap();
        let mut entries: Vec<_> = open
            .iter()
            .map(|d| crate::candle_expectations::tests::ordinary("us", "regular", day(d)))
            .collect();
        entries.extend(closed.iter().map(|d| {
            crate::candle_expectations::tests::entry(
                "us", "regular", day(d), crate::candle_expectations::CalendarState::ConfirmedClosed,
            )
        }));
        crate::wts_calendar::write_fixture(dir.path(), entries);
        dir
    }

    fn et_epoch(date: &str, hour: u32, minute: u32) -> i64 {
        let day = chrono::NaiveDate::parse_from_str(date, "%Y-%m-%d").unwrap();
        crate::us_session::local_naive_to_epoch(day.and_hms_opt(hour, minute, 0).unwrap())
    }

    /// 5m bars of one ET day from `from` (inclusive) to `to` (exclusive), volume 10 each.
    fn five_minute_bars(date: &str, from: (u32, u32), to: (u32, u32)) -> Vec<Candle> {
        let (start, end) = (et_epoch(date, from.0, from.1), et_epoch(date, to.0, to.1));
        (0..(end - start) / 300)
            .map(|i| Candle::new(start + i * 300, 100.0, 101.0, 99.0, 100.0, 10.0))
            .collect()
    }

    fn buy_when(expression: &str) -> RuntimeGraphPlan {
        let node = |id: &str, kind: &str, data: &[(&str, &str)]| RuntimeGraphNode {
            id: id.to_string(),
            kind: kind.to_string(),
            title: id.to_string(),
            data: Map::from_iter(data.iter().map(|(k, v)| (k.to_string(), Value::String(v.to_string())))),
        };
        build_plan(
            "bar_close".to_string(),
            Default::default(),
            Default::default(),
            Default::default(),
            vec![
                node("trigger", "trigger", &[("trigger", "bar_close")]),
                node("gate", "condition", &[("mode", "expression"), ("expression", expression)]),
                node("buy", "action", &[("action", "buy")]),
            ],
            vec![
                RuntimeGraphEdge { source: "trigger".into(), target: "gate".into(), branch: None },
                RuntimeGraphEdge { source: "gate".into(), target: "buy".into(), branch: Some("true".into()) },
            ],
        )
        .expect("plan")
    }

    fn replay_in(
        root: &crate::test_temp::TestTempDir, session: &str, plan: &RuntimeGraphPlan, candles: &[Candle],
    ) -> ExecutePreviewOutcome {
        replay_execute_preview_with_session(
            plan, "AAPL", candles, None, None, None,
            Some(ReplaySessionConfig {
                data_root: root.path().to_str().unwrap(),
                market_session: session,
                timeframe_minutes: 5,
                chronological: true,
            }),
        )
        .expect("replay")
    }

    #[test]
    fn b3_replay_admits_entries_only_inside_the_selected_session_and_open_calendar_day() {
        let root = us_calendar_root(&["2026-11-12"], &["2026-11-13"]);
        let always = buy_when("state.position_state == \"flat\"");
        // Premarket-only history: a `regular` replay never enters, a `premarket` one does.
        let premarket = five_minute_bars("2026-11-12", (4, 0), (9, 20));
        assert_eq!(replay_in(&root, "regular", &always, &premarket).simulated_orders, 0);
        assert_eq!(replay_in(&root, "premarket", &always, &premarket).simulated_orders, 1);
        // The regular open: the first bar completes at/after 09:30, entries are admitted.
        let through_open = five_minute_bars("2026-11-12", (4, 0), (10, 0));
        assert_eq!(replay_in(&root, "regular", &always, &through_open).simulated_orders, 1);
        // After-hours session on the same history only sees its own window.
        assert_eq!(replay_in(&root, "after", &always, &through_open).simulated_orders, 0);
        // Official holiday: known closed -> no entry.
        let holiday = five_minute_bars("2026-11-13", (9, 30), (11, 0));
        assert_eq!(replay_in(&root, "regular", &always, &holiday).simulated_orders, 0);
        // The daytime selection has no chronological input and never admits an entry.
        assert_eq!(replay_in(&root, "daytime", &always, &through_open).simulated_orders, 0);
        // Without a session config the replay is untouched (KR and the unit-test default).
        let plain = replay_execute_preview_with_session(&always, "AAPL", &premarket, None, None, None, None).unwrap();
        assert_eq!(plain.simulated_orders, 1);
    }

    /// `session.*` follows the selected session's window on the chronological line.
    #[test]
    fn n_c_session_fields_aggregate_the_selected_window_only() {
        let root = us_calendar_root(&["2026-11-12"], &[]);
        let plan = buy_when("session.volume >= 50 && state.position_state == \"flat\"");
        let bars = five_minute_bars("2026-11-12", (4, 0), (9, 25));
        // 21 premarket bars (volume 210): fires in `premarket`, and `regular` sees none of it.
        assert_eq!(replay_in(&root, "premarket", &plan, &bars).simulated_orders, 1);
        assert_eq!(replay_in(&root, "regular", &plan, &bars).simulated_orders, 0);
    }

    // ---- WTS #125 U3 / N-c: session boundary triggers and opening_range in the preview ----

    fn gnode(id: &str, kind: &str, data: Vec<(&str, Value)>) -> RuntimeGraphNode {
        RuntimeGraphNode {
            id: id.to_string(),
            kind: kind.to_string(),
            title: id.to_string(),
            data: Map::from_iter(data.into_iter().map(|(k, v)| (k.to_string(), v))),
        }
    }

    fn gedge(source: &str, target: &str, branch: Option<&str>) -> RuntimeGraphEdge {
        RuntimeGraphEdge { source: source.into(), target: target.into(), branch: branch.map(str::to_string) }
    }

    fn trigger(id: &str, kind: &str) -> RuntimeGraphNode {
        gnode(id, "trigger", vec![("trigger", Value::String(kind.into()))])
    }

    fn action(id: &str, kind: &str) -> RuntimeGraphNode {
        gnode(id, "action", vec![("action", Value::String(kind.into()))])
    }

    /// The boundary trigger buys (exits are never gated by it) and an open position is closed
    /// on the next bar: the order count shows how often the boundary fired over the replay.
    fn boundary_plan(kind: &str) -> RuntimeGraphPlan {
        build_plan(
            kind.to_string(), Default::default(), Default::default(), Default::default(),
            vec![
                trigger("boundary", kind), action("buy", "buy"),
                gnode("held", "condition", vec![
                    ("mode", Value::String("expression".into())),
                    ("expression", Value::String("state.position_state == \"in_position\"".into())),
                ]),
                action("sell", "sell"),
            ],
            vec![
                gedge("boundary", "buy", None),
                gedge("boundary", "held", None),
                gedge("held", "sell", Some("true")),
            ],
        )
        .expect("plan")
    }

    #[test]
    fn u3_preview_fires_session_open_once_on_the_open_bar_and_never_retroactively() {
        let root = us_calendar_root(&["2026-11-12"], &["2026-11-13"]);
        let plan = boundary_plan("session_open");
        let orders = |date: &str, to: (u32, u32)| {
            replay_in(&root, "regular", &plan, &five_minute_bars(date, (4, 0), to)).simulated_orders
        };
        assert_eq!(orders("2026-11-12", (9, 30)), 0, "premarket bars never fire the regular open");
        assert_eq!(orders("2026-11-12", (9, 35)), 1, "the 09:30 bar fires the open: buy");
        assert_eq!(orders("2026-11-12", (9, 40)), 2, "next bar: the bar_close sell closes it");
        // The rest of the day: no later bar fires the open again (no retroactive firing).
        assert_eq!(orders("2026-11-12", (20, 0)), 2);
        // Known holiday: the open never fires.
        let holiday = five_minute_bars("2026-11-13", (4, 0), (20, 0));
        assert_eq!(replay_in(&root, "regular", &plan, &holiday).simulated_orders, 0);
        // Premarket selection opens at 04:00 and fires exactly once, too.
        let day = five_minute_bars("2026-11-12", (4, 0), (20, 0));
        assert_eq!(replay_in(&root, "premarket", &plan, &day).simulated_orders, 2);
    }

    #[test]
    fn u3_preview_fires_session_close_once_on_the_closing_bar() {
        let root = us_calendar_root(&["2026-11-12"], &[]);
        let plan = boundary_plan("session_close");
        let orders = |to: (u32, u32)| {
            replay_in(&root, "regular", &plan, &five_minute_bars("2026-11-12", (4, 0), to)).simulated_orders
        };
        assert_eq!(orders((15, 55)), 0, "the 15:50 bar is not the close yet");
        // The 15:55 bar completes at 16:00: the close fires and buys, once.
        assert_eq!(orders((16, 0)), 1);
        assert_eq!(orders((16, 5)), 2, "the next bar closes it again");
        assert_eq!(orders((20, 0)), 2, "after-hours bars never re-fire the regular close");
    }

    /// `opening_range` follows the selected session's window on the chronological line: the
    /// regular range (high ~102) rather than the pre-market fold (high ~502).
    #[test]
    fn b3_replay_opening_range_scopes_to_the_selected_regular_session() {
        let root = us_calendar_root(&["2026-11-12"], &[]);
        let start = et_epoch("2026-11-12", 4, 0);
        let mut candles: Vec<Candle> = (0..66)
            .map(|i| Candle::new(start + 300 * i, 1.0, 500.0 + i as f64, 400.0, 1.0, 1.0))
            .collect();
        let open = et_epoch("2026-11-12", 9, 30);
        candles.extend((0..6).map(|i| Candle::new(open + 300 * i, 1.0, 100.0 + i as f64, 90.0 + i as f64, 1.0, 1.0)));
        let plan = build_plan(
            "bar_close".to_string(), Default::default(), Default::default(), Default::default(),
            vec![
                trigger("bar", "bar_close"),
                gnode("n1", "indicator", vec![
                    ("alias", Value::String("orb".into())),
                    ("indicator_id", Value::String("opening_range".into())),
                    ("output", Value::String("high".into())),
                    ("params", serde_json::json!({"opening_bars": 3})),
                ]),
                gnode("cond", "condition", vec![
                    ("mode", Value::String("expression".into())),
                    ("expression", Value::String("orb < 200 && state.position_state == \"flat\"".into())),
                ]),
                action("buy", "buy"),
            ],
            vec![gedge("bar", "cond", None), gedge("cond", "buy", Some("true"))],
        )
        .expect("plan");
        assert_eq!(replay_in(&root, "regular", &plan, &candles).simulated_orders, 1);
        // The premarket selection's range is the 04:00 fold (high 502): the condition stays false.
        assert_eq!(replay_in(&root, "premarket", &plan, &candles[..66]).simulated_orders, 0);
    }
}

#[cfg(test)]
#[path = "replay_daily_tests.rs"]
mod daily_tests;

#[cfg(test)]
#[path = "replay_alignment_tests.rs"]
mod alignment_tests;
