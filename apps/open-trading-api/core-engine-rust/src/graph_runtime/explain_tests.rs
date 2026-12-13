//! WTS #135 Slice 2: the opt-in decision record (four condition states, operand values,
//! last-bar indicator values) never changes a decision and costs nothing when not asked.
use super::*;
use crate::graph_runtime::model::{RuntimeGraphEdge, RuntimeGraphEntrypoint, RuntimeRiskSettings};
use serde_json::json;

fn node(id: &str, kind: &str, data: Value) -> RuntimeGraphNode {
    RuntimeGraphNode { id: id.into(), kind: kind.into(), title: format!("T-{id}"), data: data.as_object().unwrap().clone() }
}

fn compare(operator: &str, left: Value, right: f64) -> Value {
    let mut data = json!({"mode": "condition", "operator": operator, "right_type": "value", "right_value": right});
    for (key, value) in left.as_object().unwrap() {
        data[key] = value.clone();
    }
    data
}

fn price() -> Value {
    json!({"left_type": "price", "left_price_field": "close"})
}

fn plan(nodes: Vec<RuntimeGraphNode>, edges: &[(&str, &str, Option<&str>)]) -> RuntimeGraphPlan {
    let mut plan = RuntimeGraphPlan {
        entrypoints: vec![RuntimeGraphEntrypoint { id: "T".into(), trigger: "bar_close".into() }],
        params: BTreeMap::new(),
        state_defaults: BTreeMap::new(),
        risk: RuntimeRiskSettings::default(),
        position_sizing: None,
        nodes: nodes.into_iter().map(|n| (n.id.clone(), n)).collect(),
        incoming: HashMap::new(),
        outgoing: HashMap::new(),
    };
    for (source, target, branch) in edges {
        let edge = RuntimeGraphEdge { source: (*source).into(), target: (*target).into(), branch: branch.map(str::to_string) };
        plan.incoming.entry((*target).into()).or_default().push(edge.clone());
        plan.outgoing.entry((*source).into()).or_default().push(edge);
    }
    plan
}

fn candles(count: usize) -> Vec<Candle> {
    (0..count).map(|i| {
        let close = 100.0 + i as f64;
        Candle::new(1_000 + i as i64 * 60, close, close + 1.0, close - 1.0, close, 10.0)
    }).collect()
}

fn sma(id: &str, alias: &str, period: u32) -> RuntimeGraphNode {
    node(id, "indicator", json!({"indicator_id": "sma", "alias": alias, "output": "value", "params": {"period": period}}))
}

fn four_state_plan() -> RuntimeGraphPlan {
    plan(
        vec![
            node("T", "trigger", json!({"trigger": "bar_close"})),
            sma("i_ok", "sma3", 3),
            sma("i_nan", "sma50", 50),
            node("c_met", "condition", compare("greater_than", price(), 1.0)),
            node("c_unmet", "condition", compare("less_than", price(), 1.0)),
            node("c_err", "condition", compare("greater_than", json!({"left_type": "indicator", "left_indicator_alias": "sma50"}), 1.0)),
            node("c_unreached", "condition", compare("greater_than", price(), 1.0)),
            node("buy", "action", json!({"action": "buy"})),
        ],
        &[
            ("T", "i_ok", None), ("T", "i_nan", None),
            ("T", "c_met", None), ("T", "c_unmet", None), ("T", "c_err", None),
            ("c_unmet", "c_unreached", Some("true")),
            ("c_met", "buy", None),
        ],
    )
}

fn run_explained(plan: &RuntimeGraphPlan, rows: &[Candle]) -> (Result<RuntimeGraphSignal, String>, SignalExplain) {
    run_explained_at(plan, rows, rows.len())
}

fn run_explained_at(plan: &RuntimeGraphPlan, rows: &[Candle], evaluated_len: usize) -> (Result<RuntimeGraphSignal, String>, SignalExplain) {
    let cache = build_indicator_cache(plan, rows, None);
    explained_evaluation(
        plan, &WatchBotStockRuntime::default(), rows, None, &BTreeMap::new(), &cache,
        &legacy_bar_cycle_entrypoints(plan), &BTreeMap::new(), true, None, false, evaluated_len,
    )
}

fn status<'a>(explain: &'a SignalExplain, id: &str) -> &'a super::super::explain::ExplainConditionItem {
    explain.conditions.iter().find(|c| c.node_id == id).unwrap_or_else(|| panic!("{id} missing: {:?}", explain.conditions))
}

#[test]
fn the_four_condition_states_carry_operands_and_the_real_error() {
    let plan = four_state_plan();
    let rows = candles(10);
    let (result, explain) = run_explained(&plan, &rows);
    let signal = result.expect("evaluation");
    assert!(matches!(signal.action, Action::Buy));
    assert_eq!(signal.explain.as_ref(), Some(&explain));
    assert_eq!(explain.signal_action, "buy");
    assert_eq!(explain.evaluated_bar_ts, Some(1_000 + 9 * 60));

    let met = status(&explain, "c_met");
    assert_eq!((met.status.as_str(), met.operator.as_deref(), met.left_value, met.right_value), ("met", Some("greater_than"), Some(109.0), Some(1.0)));
    assert_eq!(met.left_label, "close");
    let unmet = status(&explain, "c_unmet");
    assert_eq!((unmet.status.as_str(), unmet.left_value), ("unmet", Some(109.0)));
    // not reached: the branch behind a false condition is "unreached", not "unmet"
    let unreached = status(&explain, "c_unreached");
    assert_eq!((unreached.status.as_str(), unreached.left_value, unreached.right_value), ("unreached", None, None));
    // a missing input (EMA-50 over 10 bars) is an error with the reason, never "unmet"
    let error = status(&explain, "c_err");
    assert_eq!(error.status, "error");
    assert_eq!(error.left_value, None);
    assert!(error.error.as_deref().is_some_and(|text| text.contains("값이 없습니다")), "{:?}", error.error);
    assert_eq!(explain.conditions.len(), 4);

    // last-bar indicator values come straight from the cache; a missing one is None, never 0
    let sma3 = explain.indicators.iter().find(|i| i.node_id == "i_ok").unwrap();
    assert_eq!(sma3.value, Some((107.0 + 108.0 + 109.0) / 3.0));
    assert_eq!((sma3.indicator_id.as_str(), sma3.series_target.as_str()), ("sma", "self"));
    assert_eq!(explain.indicators.iter().find(|i| i.node_id == "i_nan").unwrap().value, None);
}

#[test]
fn the_normal_and_replay_paths_carry_no_record_and_decide_the_same() {
    let plan = four_state_plan();
    let rows = candles(10);
    let plain = evaluate_graph_plan(&plan, &WatchBotStockRuntime::default(), &rows).expect("plain");
    assert!(plain.explain.is_none());
    let (explained, _) = run_explained(&plan, &rows);
    let explained = explained.expect("explained");
    assert_eq!(
        (format!("{:?}", plain.action), plain.reason, plain.size),
        (format!("{:?}", explained.action), explained.reason, explained.size),
        "asking for the record never changes the decision"
    );
}

#[test]
fn a_failing_condition_keeps_its_error_in_the_record_while_the_evaluation_still_fails() {
    let mut bad = json!({"mode": "expression", "expression": "close >"});
    bad["left_type"] = json!("price");
    let plan = plan(
        vec![
            node("T", "trigger", json!({"trigger": "bar_close"})),
            node("c_bad", "condition", bad),
            node("c_after", "condition", compare("greater_than", price(), 1.0)),
            node("c_lonely", "condition", compare("greater_than", price(), 1.0)),
            node("sell", "action", json!({"action": "sell"})),
        ],
        &[("T", "c_bad", None), ("c_bad", "c_after", Some("true")), ("c_after", "sell", None)],
    );
    let (result, explain) = run_explained(&plan, &candles(5));
    assert!(result.is_err());
    let item = status(&explain, "c_bad");
    assert_eq!(item.status, "error");
    assert!(item.error.is_some());
    assert_eq!(explain.signal_action, "hold");
    // every other condition node is still shown, as unreached, in a stable order
    for id in ["c_after", "c_lonely"] {
        assert_eq!(status(&explain, id).status, "unreached", "{id}");
    }
    assert_eq!(explain.conditions.len(), 3);
}

#[test]
fn a_condition_the_c1_guard_made_inert_is_an_error_not_unmet() {
    let plan = plan(
        vec![
            node("T", "trigger", json!({"trigger": "bar_close"})),
            node("aux", "indicator", json!({"indicator_id": "sma", "alias": "aux", "output": "value", "params": {"period": 3}, "series_target": "kospi"})),
            node("c_aux", "condition", compare("greater_than", json!({"left_type": "indicator", "left_indicator_alias": "aux"}), 1.0)),
            node("buy", "action", json!({"action": "buy"})),
        ],
        &[("T", "aux", None), ("aux", "c_aux", None), ("c_aux", "buy", None)],
    );
    let rows = candles(10);
    let guarded = guard_observation_dependencies(&plan, "1m", Some(&rows), None);
    let (result, explain) = run_explained(&guarded, &rows);
    assert!(!matches!(result.expect("evaluation").action, Action::Buy));
    let item = status(&explain, "c_aux");
    assert_eq!(item.status, "error", "{item:?}");
    assert!(item.error.as_deref().is_some_and(|text| text.contains("관측 자료")));
}

#[test]
fn with_a_forming_bar_appended_the_record_reads_the_closed_bar_like_the_conditions() {
    // 10 candles, the last one still forming: the conditions judge the 9 closed bars.
    let rows = candles(10);
    let mut plan = plan(
        vec![
            node("T", "trigger", json!({"trigger": "bar_close"})),
            sma("i_ok", "sma3", 3),
            node("c_ma", "condition", compare("greater_than", json!({"left_type": "indicator", "left_indicator_alias": "sma3"}), 1.0)),
            node("buy", "action", json!({"action": "buy"})),
        ],
        &[("T", "i_ok", None), ("T", "c_ma", None), ("c_ma", "buy", None)],
    );
    crate::watch_bot::history::align_primary_condition_cursors(&mut plan, "1d", &rows, 9);
    let (result, explain) = run_explained_at(&plan, &rows, 9);
    result.expect("evaluation");
    let closed_sma = (106.0 + 107.0 + 108.0) / 3.0; // closes of bars 6..=8
    let forming_sma = (107.0 + 108.0 + 109.0) / 3.0;
    assert_eq!(explain.evaluated_bar_ts, Some(rows[8].ts), "not the forming bar's time");
    let value = explain.indicators.iter().find(|i| i.node_id == "i_ok").unwrap().value;
    assert_eq!(value, Some(closed_sma));
    assert_ne!(value, Some(forming_sma));
    let condition = status(&explain, "c_ma");
    assert_eq!(condition.left_value, value, "indicator list and condition operand agree");
}

#[test]
fn us_opening_range_lines_are_scoped_to_the_selected_session_like_the_evaluation() {
    use chrono::TimeZone;
    let ny = chrono_tz::America::New_York;
    let at = |h: u32, m: u32| ny.with_ymd_and_hms(2026, 12, 10, h, m, 0).unwrap().timestamp();
    // 2 pre-market bars, then the regular session opens at 09:30 ET
    let rows = vec![
        Candle::new(at(8, 0), 50.0, 60.0, 49.0, 55.0, 1.0),
        Candle::new(at(8, 5), 55.0, 70.0, 54.0, 60.0, 1.0),
        Candle::new(at(9, 30), 100.0, 101.0, 99.0, 100.0, 1.0),
        Candle::new(at(9, 35), 100.0, 103.0, 99.0, 102.0, 1.0),
    ];
    let plan = plan(
        vec![node("T", "trigger", json!({"trigger": "bar_close"})),
            node("or", "indicator", json!({"indicator_id": "opening_range", "alias": "orh", "output": "high", "params": {"opening_bars": 1}}))],
        &[("T", "or", None)],
    );
    let market = Some(crate::indicator_context::EvalMarket::new(true));
    let state = BTreeMap::from([
        ("__n2_session_timezone".to_string(), json!(crate::us_session::ZONE_NAME)),
        ("__n2_market_session".to_string(), json!("regular")),
    ]);
    let scoped = chart_indicator_lines(&plan, &rows, "5m", market.clone(), Some(&state));
    let plain = chart_indicator_lines(&plan, &rows, "5m", market, None);
    assert_eq!(scoped[0].values[2], 101.0, "first regular bar freezes the range");
    assert!(scoped[0].values[0].is_nan() && scoped[0].values[1].is_nan(), "pre-market stays outside the regular range");
    assert_ne!(
        plain[0].values.iter().map(|v| v.to_bits()).collect::<Vec<_>>(),
        scoped[0].values.iter().map(|v| v.to_bits()).collect::<Vec<_>>(),
        "without the session keys the KST-date grouping would draw a different line"
    );
}

#[test]
fn between_negate_and_unknown_nodes_are_recorded_with_the_three_valued_verdict() {
    let rows = candles(10); // close 100..109 at the last bar = 109
    let between = |low: f64, high: f64, negate: bool| json!({
        "mode": "condition", "operator": "between", "negate": negate,
        "left_type": "price", "left_price_field": "close",
        "low_type": "value", "low_value": low, "high_type": "value", "high_value": high,
    });
    let plan = plan(
        vec![
            node("T", "trigger", json!({"trigger": "bar_close"})),
            node("c_in", "condition", between(100.0, 120.0, false)),
            node("c_neg", "condition", between(100.0, 120.0, true)),
            sma("i_nan", "sma50", 50),
            // unknown (no 50-bar history) stays unknown under negate: never "unmet"/met
            node("c_unknown_neg", "condition", {
                let mut d = compare("greater_than", json!({"left_type": "indicator", "left_indicator_alias": "sma50"}), 1.0);
                d["negate"] = json!(true);
                d
            }),
            node("buy", "action", json!({"action": "buy"})),
        ],
        &[("T", "i_nan", None), ("T", "c_in", None), ("T", "c_neg", None), ("T", "c_unknown_neg", None), ("c_in", "buy", None)],
    );
    let (result, explain) = run_explained(&plan, &rows);
    assert!(matches!(result.unwrap().action, Action::Buy));
    let c_in = status(&explain, "c_in");
    assert_eq!((c_in.status.as_str(), c_in.operator.as_deref(), c_in.left_value), ("met", Some("between"), Some(109.0)));
    assert_eq!(status(&explain, "c_neg").status, "unmet");
    let unknown = status(&explain, "c_unknown_neg");
    assert_eq!(unknown.status, "error");
    assert!(unknown.error.is_some());
}
