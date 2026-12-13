//! Dependency-local graph guard for C1 unavailable inputs. A blocked data node
//! and every node downstream of it are made unreachable before set_state passes;
//! independent risk, exit and constant branches remain executable.

use super::*;

pub(super) const BLOCKED_KIND_KEY: &str = "__c1_blocked_kind";

fn block_downstream(plan: &RuntimeGraphPlan, initial: HashSet<String>) -> RuntimeGraphPlan {
    let mut guarded = plan.clone();
    let mut blocked = initial;
    let mut queue = blocked.iter().cloned().collect::<VecDeque<_>>();
    while let Some(id) = queue.pop_front() {
        for edge in plan.outgoing.get(&id).into_iter().flatten() {
            if blocked.insert(edge.target.clone()) {
                queue.push_back(edge.target.clone());
            }
        }
    }
    // Keeping the original edges prevents a now-orphaned action from becoming
    // an implicit root. A trigger node has no predicate or state side effect.
    for id in blocked {
        if let Some(node) = guarded.nodes.get_mut(&id) {
            // Remember what the node was so the Explain record can say "error", not "unmet".
            node.data.insert(BLOCKED_KIND_KEY.to_string(), Value::String(node.kind.clone()));
            node.kind = "trigger".to_string();
            guarded.entrypoints.retain(|entry| entry.id != id);
        }
    }
    guarded
}

pub(crate) fn guard_observation_dependencies(
    plan: &RuntimeGraphPlan,
    base_timeframe: &str,
    primary_rows: Option<&[Candle]>,
    series_context: Option<&RuntimeSeriesContext>,
) -> RuntimeGraphPlan {
    let mut blocked = HashSet::new();
    // Without a loaded series context every non-primary input stays blocked (the
    // original blanket refusal). With one, a non-primary input is judged by what
    // was actually received: present, aligned and finite at every position read.
    let loaded = |target: &str, timeframe: &str| {
        series_context.is_some_and(|context| {
            context.series.contains_key(&RuntimeSeriesRef::new(target, timeframe))
        })
    };
    let mut expression_requirements = HashMap::new();
    for node in plan.nodes.values() {
        if node.kind == "indicator" {
            let source = crate::graph_runtime::model::node_series_ref(node, base_timeframe);
            let is_benchmark = node
                .data
                .get("indicator_id")
                .and_then(Value::as_str)
                .is_some_and(crate::graph_runtime::model::is_benchmark_indicator_id);
            // All current non-self targets and benchmark sources are index
            // families. Their anchor policy remains an explicit user decision.
            let indicator_id = node
                .data
                .get("indicator_id")
                .and_then(Value::as_str)
                .unwrap_or_default();
            let output = node
                .data
                .get("output")
                .and_then(Value::as_str)
                .unwrap_or("value");
            let params = node
                .data
                .get("params")
                .and_then(Value::as_object)
                .map(|params| {
                    params
                        .iter()
                        .map(|(name, value)| {
                            (name.clone(), resolve_param_value(value, &plan.params))
                        })
                        .collect::<BTreeMap<_, _>>()
                })
                .unwrap_or_default();
            let requirement =
                crate::c1_preparation::requirements::builder(indicator_id, output, &params, 0);
            let requirement_available = requirement.as_ref().is_ok_and(|requirement| {
                !requirement.window_authority
                    && primary_rows.is_some_and(|rows| rows.len() >= requirement.bars as usize)
            });
            let unbound_self_aux = source.target == "self"
                && source.timeframe
                    != crate::graph_runtime::model::normalize_series_timeframe(
                        base_timeframe,
                        base_timeframe,
                    );
            let aux_unavailable = if is_benchmark {
                series_context.is_none_or(|context| {
                    !context.benchmarks.contains_key(&node.id)
                        || context.benchmark_errors.contains_key(&node.id)
                })
            } else if source.target != "self" || unbound_self_aux {
                !loaded(&source.target, &source.timeframe)
            } else {
                false
            };
            // A benchmark's requirement is the benchmark's own, a loaded auxiliary
            // series has its own bar count: both are proven by the finite value at
            // the cursor checked below, not by the primary row count.
            let aux_source = is_benchmark || source.target != "self" || unbound_self_aux;
            if aux_unavailable || (!aux_source && !requirement_available) {
                blocked.insert(node.id.clone());
            } else if let (Some(alias), Ok(requirement)) =
                (node.data.get("alias").and_then(Value::as_str), requirement)
            {
                // An auxiliary alias is proven by the finite-value check below (its own
                // axis), so it needs no primary-row requirement here.
                let bars = if aux_source { 1 } else { requirement.bars };
                expression_requirements.insert(alias.to_string(), bars);
            }
            continue;
        }
        if node.kind == "condition" {
            let has_index_operand = crate::graph_runtime::model::CONDITION_OPERANDS.into_iter().any(|side| {
                node.data
                    .get(&format!("{side}_series_target"))
                    .and_then(Value::as_str)
                    .map(crate::graph_runtime::model::normalize_series_target)
                    .is_some_and(|target| target != "self")
            });
            let has_unbound_aux = crate::graph_runtime::model::CONDITION_OPERANDS.into_iter().any(|side| {
                let target = node
                    .data
                    .get(&format!("{side}_series_target"))
                    .and_then(Value::as_str)
                    .map(crate::graph_runtime::model::normalize_series_target)
                    .unwrap_or_else(|| "self".into());
                let timeframe = node
                    .data
                    .get(&format!("{side}_series_timeframe"))
                    .and_then(Value::as_str)
                    .map(|value| {
                        crate::graph_runtime::model::normalize_series_timeframe(
                            value,
                            base_timeframe,
                        )
                    })
                    .unwrap_or_else(|| {
                        crate::graph_runtime::model::normalize_series_timeframe(
                            base_timeframe,
                            base_timeframe,
                        )
                    });
                target == "self"
                    && timeframe
                        != crate::graph_runtime::model::normalize_series_timeframe(
                            base_timeframe,
                            base_timeframe,
                        )
            });
            let mode = node
                .data
                .get("mode")
                .and_then(Value::as_str)
                .unwrap_or("condition");
            let candle_operand = crate::graph_runtime::model::CONDITION_OPERANDS.into_iter().any(|side| {
                !matches!(
                    node.data
                        .get(&format!("{side}_type"))
                        .and_then(Value::as_str)
                        .unwrap_or("price"),
                    "value" | "state" | "parameter" | "event" | "fundamental"
                )
            });
            let cross_needs_previous = node
                .data
                .get("operator")
                .and_then(Value::as_str)
                .is_some_and(|operator| operator.to_ascii_lowercase().contains("cross"));
            let operand_unloaded = ["left", "right"].into_iter().any(|side| {
                let target = node
                    .data
                    .get(&format!("{side}_series_target"))
                    .and_then(Value::as_str)
                    .map(crate::graph_runtime::model::normalize_series_target)
                    .unwrap_or_else(|| "self".into());
                let timeframe = node
                    .data
                    .get(&format!("{side}_series_timeframe"))
                    .and_then(Value::as_str)
                    .map(|value| crate::graph_runtime::model::normalize_series_timeframe(value, base_timeframe))
                    .unwrap_or_else(|| {
                        crate::graph_runtime::model::normalize_series_timeframe(base_timeframe, base_timeframe)
                    });
                let primary = target == "self"
                    && timeframe
                        == crate::graph_runtime::model::normalize_series_timeframe(base_timeframe, base_timeframe);
                !primary && !loaded(&target, &timeframe)
            });
            if operand_unloaded
                || (series_context.is_none() && (has_index_operand || has_unbound_aux))
                || (mode != "expression"
                    && candle_operand
                    && primary_rows
                        .is_none_or(|rows| rows.len() < if cross_needs_previous { 2 } else { 1 }))
            {
                blocked.insert(node.id.clone());
            }
        }
    }

    // Evaluate actual expression ASTs for availability before the interpreter's
    // boolean traversal or set_state convergence passes. Missing requirements,
    // nested windows, bars_since and session authority remain typed errors;
    // actual short-circuit order still permits an independent known branch.
    let empty_state = BTreeMap::<String, Value>::new();
    let empty_fundamentals = BTreeMap::<String, f64>::new();
    let rows = primary_rows.unwrap_or(&[]);
    let cache = build_indicator_cache(plan, rows, series_context);
    // A non-primary indicator whose aligned value is not finite where it is read
    // (cursor, closed offset, cross previous bar) would silently turn its condition
    // into `false` — and an `else` branch into a sell. Block it and what follows.
    if series_context.is_some() {
        let alias_of = |id: &str| plan.nodes.get(id).and_then(|n| n.data.get("alias")).and_then(Value::as_str);
        let mut reads: HashMap<String, usize> = HashMap::new();
        for node in plan.nodes.values().filter(|n| n.kind == "condition") {
            let offset = if node.data.get("candle_reference").and_then(Value::as_str) == Some("closed_offset") {
                node.data.get("candle_offset_bars").and_then(Value::as_u64).unwrap_or(1) as usize
            } else {
                0
            };
            let cross = node.data.get("operator").and_then(Value::as_str)
                .is_some_and(|op| op.to_ascii_lowercase().contains("cross"));
            if node.data.get("mode").and_then(Value::as_str) == Some("expression") {
                let text = node.data.get("expression").and_then(Value::as_str).unwrap_or_default();
                let aliases: HashSet<String> = plan
                    .nodes
                    .values()
                    .filter(|n| n.kind == "indicator")
                    .filter_map(|n| n.data.get("alias").and_then(Value::as_str).map(str::to_string))
                    .collect();
                match crate::graph_runtime::expression::observed_series_dependencies(
                    text,
                    &plan.params,
                    &aliases,
                    crate::c1_preparation::requirements::LIMIT as usize,
                ) {
                    Ok(deps) => {
                        for (alias, values) in deps.indicator_offsets {
                            let need = offset + values.iter().copied().max().unwrap_or(0);
                            let slot = reads.entry(alias).or_default();
                            *slot = (*slot).max(need);
                        }
                    }
                    Err(_) => {
                        for alias in &aliases {
                            reads.insert(alias.clone(), usize::MAX / 2);
                        }
                    }
                }
            }
            for key in ["left_indicator_alias", "right_indicator_alias"] {
                if let Some(alias) = node.data.get(key).and_then(Value::as_str) {
                    let need = offset + usize::from(cross);
                    let slot = reads.entry(alias.to_string()).or_default();
                    *slot = (*slot).max(need);
                }
            }
        }
        for node in plan.nodes.values().filter(|n| n.kind == "indicator") {
            let source = crate::graph_runtime::model::node_series_ref(node, base_timeframe);
            let aux = source.target != "self"
                || source.timeframe != crate::graph_runtime::model::normalize_series_timeframe(base_timeframe, base_timeframe)
                || node.data.get("indicator_id").and_then(Value::as_str)
                    .is_some_and(crate::graph_runtime::model::is_benchmark_indicator_id);
            let Some(alias) = alias_of(&node.id) else { continue };
            if !aux || blocked.contains(&node.id) {
                continue;
            }
            let back = reads.get(alias).copied().unwrap_or(0);
            let finite = |back: usize| {
                cache.get(alias).and_then(|values| values.len().checked_sub(1 + back).and_then(|i| values.get(i)))
                    .is_some_and(|value| value.is_finite())
            };
            if !(0..=back).all(finite) {
                blocked.insert(node.id.clone());
            }
        }
    }
    // ADX/ADXR readiness is data-dependent, not just the minimum warmup count.
    // Block descendants before boolean traversal can treat missing as false.
    for node in plan.nodes.values().filter(|node| node.kind == "indicator") {
        if node.data.get("indicator_id").and_then(Value::as_str)
            .is_some_and(|id| matches!(id, "adx" | "adx_plus_di" | "adx_minus_di" | "adxr"))
        {
            let alias = node.data.get("alias").and_then(Value::as_str).unwrap_or(&node.id);
            if cache.get(alias).and_then(|values| values.last()).is_none_or(|value| !value.is_finite()) {
                blocked.insert(node.id.clone());
            }
        }
    }
    let cursor = rows.len().saturating_sub(1);
    let context = ExpressionContext {
        candles: rows,
        state: &empty_state,
        params: &plan.params,
        indicator_series: &cache,
        fundamentals: &empty_fundamentals,
        cursor,
    };
    let mut facts = crate::graph_runtime::expression::c1_checked::Facts::new(cursor);
    facts.requirements = expression_requirements;
    for node in plan.nodes.values() {
        let expression = if node.kind == "condition"
            && node.data.get("mode").and_then(Value::as_str) == Some("expression")
        {
            node.data.get("expression").and_then(Value::as_str)
        } else if node.kind == "state" {
            node.data.get("write_expression").and_then(Value::as_str)
        } else {
            None
        };
        if expression.is_some_and(|expression| {
            crate::graph_runtime::expression::c1_checked::evaluate(expression, &context, &facts)
                .is_err()
        }) {
            blocked.insert(node.id.clone());
        }
    }
    block_downstream(plan, blocked)
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::graph_runtime::model::{
        RuntimeGraphEdge, RuntimeGraphEntrypoint, RuntimeGraphNode, RuntimeRiskSettings,
    };
    use serde_json::json;

    fn node(id: &str, kind: &str, data: Value) -> RuntimeGraphNode {
        RuntimeGraphNode {
            id: id.into(),
            kind: kind.into(),
            title: id.into(),
            data: data.as_object().unwrap().clone(),
        }
    }

    fn fixture(target: &str) -> RuntimeGraphPlan {
        let nodes = vec![
            node("trigger", "trigger", json!({"trigger":"bar_close"})),
            node(
                "indicator",
                "indicator",
                json!({
                    "indicator_id":"sma", "alias":"sma20", "output":"value",
                    "params":{"period":20}, "series_target":target
                }),
            ),
            node("buy", "action", json!({"action":"buy"})),
            node("risk", "risk", json!({"rule":"stop_loss"})),
            node("sell", "action", json!({"action":"sell"})),
        ];
        let mut plan = RuntimeGraphPlan {
            entrypoints: vec![RuntimeGraphEntrypoint {
                id: "trigger".into(),
                trigger: "bar_close".into(),
            }],
            params: BTreeMap::new(),
            state_defaults: BTreeMap::new(),
            risk: RuntimeRiskSettings {
                stop_loss_pct: Some(5.0),
                ..Default::default()
            },
            position_sizing: None,
            nodes: nodes
                .into_iter()
                .map(|node| (node.id.clone(), node))
                .collect(),
            incoming: HashMap::new(),
            outgoing: HashMap::new(),
        };
        for (source, target, branch) in [
            ("trigger", "indicator", None),
            ("indicator", "buy", None),
            ("trigger", "risk", None),
            ("risk", "sell", Some("true")),
        ] {
            let edge = RuntimeGraphEdge {
                source: source.into(),
                target: target.into(),
                branch: branch.map(str::to_string),
            };
            plan.incoming
                .entry(target.into())
                .or_default()
                .push(edge.clone());
            plan.outgoing.entry(source.into()).or_default().push(edge);
        }
        plan
    }

    #[test]
    fn c1_unavailable_branch_cannot_buy_or_mutate_independent_protection() {
        let candle = Candle::new(1, 90.0, 91.0, 89.0, 90.0, 1.0);
        let rows = [candle];
        for target in ["self", "kospi"] {
            let plan = guard_observation_dependencies(&fixture(target), "1m", Some(&rows), None);
            let held: WatchBotStockRuntime = serde_json::from_value(json!({
                "code":"SYNTH",
                "graph_state":{
                    "position_state":"long", "entry_price":100.0,
                    "highest_since_entry":100.0
                }
            }))
            .unwrap();
            let signal = evaluate_graph_plan(&plan, &held, &rows).unwrap();
            assert!(matches!(signal.action, Action::Sell));

            let flat: WatchBotStockRuntime =
                serde_json::from_value(json!({"code":"SYNTH"})).unwrap();
            let signal = evaluate_graph_plan(&plan, &flat, &rows).unwrap();
            assert!(!matches!(signal.action, Action::Buy));
        }
    }

    #[test]
    fn every_triggered_risk_rule_marks_the_sell_protective_and_a_plain_sell_does_not() {
        let rows = [Candle::new(1, 90.0, 91.0, 89.0, 90.0, 1.0)];
        let held: WatchBotStockRuntime = serde_json::from_value(json!({
            "code":"SYNTH",
            "graph_state":{
                "position_state":"long", "entry_price":100.0,
                "highest_since_entry":110.0, "entry_time": 1
            }
        }))
        .unwrap();
        for (rule, protective) in [
            ("stop_loss", true),
            ("break_even", true),
            ("trailing_stop", true),
            ("take_profit", true),
            ("time_window_guard", true),
        ] {
            let mut plan = fixture("self");
            plan.nodes.get_mut("risk").unwrap().data.insert("rule".into(), json!(rule));
            plan.risk.trailing_stop_pct = Some(5.0);
            plan.risk.break_even_pct = Some(1.0);
            plan.risk.take_profit_pct = Some(5.0);
            plan.nodes.get_mut("risk").unwrap().data.extend([("after".to_string(), json!("10:00")), ("before".to_string(), json!("15:20"))]);
            let rows = if rule == "take_profit" { [Candle::new(1, 120.0, 121.0, 119.0, 120.0, 1.0)] } else { rows };
            if rule == "take_profit" {
                // a plain take profit keeps ordinary exit precedence (the other rules are
                // F20 risk-first and win over the competing Buy kept in this plan): no
                // competing Buy, only the gate-exempt flag is checked
                plan.outgoing.get_mut("indicator").unwrap().clear();
                plan.nodes.get_mut("buy").unwrap().kind = "trigger".into();
            }
            let signal = evaluate_graph_plan(&plan, &held, &rows).unwrap();
            assert!(matches!(signal.action, Action::Sell), "{rule}: {:?} {}", signal.action, signal.reason);
            assert_eq!(signal.protective_risk_exit, protective, "{rule}");
        }
        // A strategy exit wired straight from the trigger is an ordinary Sell.
        let mut plan = fixture("self");
        let edge = RuntimeGraphEdge { source: "trigger".into(), target: "sell".into(), branch: None };
        plan.incoming.entry("sell".into()).or_default().push(edge.clone());
        plan.outgoing.entry("trigger".into()).or_default().push(edge);
        plan.nodes.remove("risk");
        plan.outgoing.get_mut("indicator").unwrap().clear();
        plan.nodes.get_mut("buy").unwrap().kind = "trigger".into();
        let signal = evaluate_graph_plan(&plan, &held, &rows).unwrap();
        assert!(matches!(signal.action, Action::Sell));
        assert!(!signal.protective_risk_exit);
    }
}
