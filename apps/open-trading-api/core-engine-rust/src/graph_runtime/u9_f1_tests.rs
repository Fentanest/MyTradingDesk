// Sol independent.rs inputs; expectations now assert the repaired contract.
use super::*;
use serde_json::json;
fn node(id: &str, kind: &str, data: Value) -> RuntimeGraphNode {
    RuntimeGraphNode {
        id: id.into(),
        kind: kind.into(),
        title: id.into(),
        data: data.as_object().unwrap().clone(),
    }
}
fn plan(nodes: Vec<RuntimeGraphNode>) -> RuntimeGraphPlan {
    RuntimeGraphPlan {
        entrypoints: vec![],
        params: BTreeMap::new(),
        state_defaults: BTreeMap::new(),
        risk: Default::default(),
        position_sizing: None,
        nodes: nodes.into_iter().map(|n| (n.id.clone(), n)).collect(),
        incoming: HashMap::new(),
        outgoing: HashMap::new(),
    }
}
fn bar(ts: i64, close: f64) -> Candle {
    Candle::new(ts, close, close, close, close, 10.)
}
fn ctx(source: Vec<Candle>) -> RuntimeSeriesContext {
    RuntimeSeriesContext {
        base_timeframe: "1m".into(),
        series: HashMap::from([(RuntimeSeriesRef::new("kospi", "5m"), source)]),
        ..Default::default()
    }
}
#[test]
fn u9_f1_reviewer_wts_cross_and_expression_change_without_replay_flag() {
    let cond = node(
        "condition",
        "condition",
        json!({"left_type":"price","left_price_field":"close","left_series_target":"kospi","left_series_timeframe":"5m","right_type":"value","right_value":1.5,"operator":"cross_above","series_target":"kospi","series_timeframe":"5m","candle_reference":"last_closed"}),
    );
    let expression = node(
        "expression",
        "condition",
        json!({"mode":"expression","expression":"v > 1.5","series_target":"kospi","series_timeframe":"5m"}),
    );
    let p = plan(vec![
        cond.clone(),
        expression.clone(),
        node(
            "indicator",
            "indicator",
            json!({"alias":"v","indicator_id":"price_source","output":"close","series_target":"kospi","series_timeframe":"5m"}),
        ),
    ]);
    let base: Vec<_> = [300, 360, 420, 480, 600, 660]
        .iter()
        .map(|t| bar(*t, 999.))
        .collect();
    let context = ctx(vec![bar(300, 1.), bar(600, 2.)]);
    let cache = build_indicator_cache(&p, &base, Some(&context));
    let old = evaluate_condition_node(
        &cond,
        &base,
        &cache,
        &BTreeMap::new(),
        &p.params,
        Some(&context),
        &BTreeMap::new(),
    )
    .unwrap();
    let old_expr = evaluate_condition_node(
        &expression,
        &base,
        &cache,
        &BTreeMap::new(),
        &p.params,
        Some(&context),
        &BTreeMap::new(),
    )
    .unwrap();
    assert!(!old);
    assert!(old_expr);
    println!("WTS U9: cross={old}, expression={old_expr}");
}

#[test]
fn scoped_between_uses_low_and_high_indicator_bounds() {
    let source = vec![bar(300, 100.), bar(600, 110.), bar(900, 120.)];
    let base = vec![bar(900, 999.)];
    let mut context = RuntimeSeriesContext {
        base_timeframe: "1m".into(),
        series: HashMap::from([(RuntimeSeriesRef::new("kospi", "1d"), source)]),
        ..Default::default()
    };
    context.market = None;
    let p = plan(vec![
        node("lo", "indicator", json!({"alias":"lo","indicator_id":"price_source","output":"close","series_target":"kospi","series_timeframe":"1d"})),
        node("hi", "indicator", json!({"alias":"hi","indicator_id":"price_source","output":"close","series_target":"kospi","series_timeframe":"1d"})),
        node("between", "condition", json!({
            "mode":"condition",
            "candle_reference":"closed_offset","candle_offset_bars":1,
            "series_target":"kospi","series_timeframe":"1d",
            "left_type":"price","left_price_field":"close",
            "operator":"between",
            "low_type":"indicator","low_indicator_alias":"lo",
            "high_type":"indicator","high_indicator_alias":"hi"
        })),
    ]);
    let cache = build_indicator_cache(&p, &base, Some(&context));
    let node = p.nodes.get("between").unwrap();
    assert!(evaluate_scoped_condition_node(
        node, &p, &base, &cache, &BTreeMap::new(), Some(&context), &BTreeMap::new(), None
    ).unwrap());
}

#[test]
fn scoped_expression_reads_indicator_alias_from_auxiliary_series() {
    let source = vec![bar(300, 100.), bar(600, 200.)];
    let base = vec![bar(300, 999.), bar(600, 999.)];
    let context = RuntimeSeriesContext {
        base_timeframe: "1m".into(),
        series: HashMap::from([(RuntimeSeriesRef::new("kospi", "1d"), source)]),
        ..Default::default()
    };
    let p = plan(vec![
        node("aux", "indicator", json!({"alias":"aux","indicator_id":"price_source","output":"close","series_target":"kospi","series_timeframe":"1d"})),
        node("expr", "condition", json!({
            "mode":"expression",
            "expression":"aux > 50",
            "candle_reference":"closed_offset","candle_offset_bars":1,
            "series_target":"kospi","series_timeframe":"1d"
        })),
    ]);
    let cache = build_indicator_cache(&p, &base, Some(&context));
    let node = p.nodes.get("expr").unwrap();
    assert!(evaluate_scoped_condition_node(
        node, &p, &base, &cache, &BTreeMap::new(), Some(&context), &BTreeMap::new(), None
    ).unwrap());
}
