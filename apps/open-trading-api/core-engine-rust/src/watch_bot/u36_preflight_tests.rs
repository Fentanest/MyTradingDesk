//! U36 invalid inputs: HMA(1), MassIndex sumPeriod=0, and Sol's CHOP(1).
use std::collections::BTreeMap;
use serde_json::{json, Value};
use crate::{parser, state::EngineState, watch_bot::WatchBotJobConfig};

fn assert_preflight_rejected(yaml: &str, overrides: BTreeMap<String, Value>, native: &str) {
    let doc = parser::parse_yaml_str(yaml).unwrap();
    let error = crate::graph_runtime::model::build_plan_from_strategy(&doc, &overrides).unwrap_err();
    assert!(error.starts_with("INDICATOR_PARAMETER_INVALID: strategy.indicators[0].params"), "{error}");
    assert!(error.contains("Parameter"), "{error}");
    assert_eq!(crate::strategy::conditions_from_strategy_staged_with_params(&doc, &overrides).unwrap_err(), error);
    let staged = crate::strategy::StrategyStageDsl {
        entry: native.into(), trading: String::new(), exit: String::new(),
    };
    assert!(crate::strategy::conditions_from_stage_dsl(&staged).unwrap_err()
        .starts_with("INDICATOR_PARAMETER_INVALID: strategy.entry.conditions[0].left"));
    if overrides.is_empty() {
        // Import validation uses the YAML defaults, so it blocks these too.
        let report = crate::strategy_import_validate::validate_import_yaml(yaml);
        assert!(!report.valid && report.errors.iter().any(|e| e.starts_with("INDICATOR_PARAMETER_INVALID")), "{:?}", report);
    }

    // Use the original unresolved params in the builder graph, including the override.
    let indicator = &doc.strategy.indicators.as_ref().unwrap()[0];
    let graph = json!({"entry_trigger":"bar_close", "nodes":[
        {"id":"trigger_bar_close", "kind":"trigger", "data":{"trigger":"bar_close"}},
        {"id":"i", "kind":"indicator", "data":{"indicator_id":indicator.id, "params":indicator.params}}
    ], "edges":[]});
    let builder = json!({"algorithm":{"runtimeParams":[{"name":"p","defaultValue":25}], "graph":graph}});
    let graph_error = crate::graph_runtime::model::build_plan_from_builder_state(&builder, &overrides).unwrap_err();
    assert!(graph_error.starts_with("INDICATOR_PARAMETER_INVALID: graph.nodes.i.data.params"), "{graph_error}");
    let mut graph_doc = doc.clone();
    graph_doc.strategy.indicators = None;
    graph_doc.strategy.entry = None;
    graph_doc.strategy.graph = Some(serde_json::from_value(graph).unwrap());
    assert_eq!(crate::graph_runtime::model::build_plan_from_strategy(&graph_doc, &overrides).unwrap_err(), graph_error);

    // Isolated synthetic storage only. No EngineState::new, env credentials, or worker startup.
    let test_temp = crate::test_temp::TestTempDir::new("u36-preflight");
    let root = test_temp.path().to_path_buf();
    std::fs::create_dir_all(root.join("shared/strategies")).unwrap();
    std::fs::write(root.join("shared/strategies/invalid.kis.yaml"), yaml).unwrap();
    let state = EngineState {
        candles: crate::candle::CandleStore::new(),
        fundamentals: crate::fundamentals::FundamentalsStore::new(),
        http: reqwest::Client::builder().no_proxy().build().unwrap(),
        auth: None, ls_auth: None,
        data_root: root.to_str().unwrap().into(),
        gateway_internal_url: String::new(), context_service_url: String::new(),
        realtime_hub: crate::ws::RealtimeHub::new(),
        watch_bot: crate::watch_bot::WatchBotManager::default(),
    };
    let mut config: WatchBotJobConfig = serde_json::from_value(json!({
        "id":"invalid", "name":"invalid", "strategy_name":"invalid", "strategy_id":"invalid",
        "stocks":[{"code":"005930"}], "market_session":"J", "params":overrides
    })).unwrap();
    assert_eq!(super::validate_session_activation(&state, &config).unwrap_err(), error);
    config.builder_state = Some(builder);
    assert_eq!(super::validate_session_activation(&state, &config).unwrap_err(), graph_error);
    println!("{}: WTS graph/legacy/custom/watch-bot rejected before execution: {error}", indicator.id);
    drop(state);
}

#[test]
fn u36_preflight_hma_sol_counterexample() {
    // The exact strategy text from Sol's preflight-probe.rs.
    assert_preflight_rejected(r#"
version: '1.1'
metadata:
  name: Reviewer HMA invalid
strategy:
  id: reviewer_hma_invalid
  indicators:
    - id: hma
      alias: h
      params: {period: 1}
  entry:
    logic: AND
    conditions:
      - indicator: h
        operator: greater_than
        value: 0
"#, BTreeMap::new(), "hma(1) > 0");
}

#[test]
fn u36_preflight_mass_index_final_parameter() {
    assert_preflight_rejected(r#"
version: '1.1'
metadata: {name: MassIndex invalid}
strategy:
  id: mass_index_invalid
  params:
    p: {type: int, default: 25}
  indicators:
    - id: mass_index
      alias: m
      params: {ema_period: 9, sum_period: $p}
  entry:
    logic: AND
    conditions:
      - {indicator: m, operator: greater_than, value: 0}
"#, BTreeMap::from([("p".into(), json!(0))]), "mass_index(9,0) > 0");
}

#[test]
fn u36_preflight_chop_sol_counterexample() {
    // The exact strategy text from Sol's chop-one-probe.rs; no parameter variants.
    assert_preflight_rejected(r#"
version: '1.1'
metadata:
  name: Reviewer CHOP invalid
strategy:
  id: reviewer_chop_invalid
  indicators:
    - id: chop
      alias: h
      params: {period: 1}
  entry:
    logic: AND
    conditions:
      - indicator: h
        operator: greater_than
        value: 0
"#, BTreeMap::new(), "chop(1) > 0");
}

#[test]
fn u36c_indicator_regression_undefined_parameter_preflight() {
    // One counterexample: Fit.Line with x=[1] has zero slope denominator.
    assert_preflight_rejected(r#"
version: '1.1'
metadata: {name: Regression undefined}
strategy:
  id: regression_invalid
  indicators:
    - id: regression
      alias: r
      params: {period: 1}
  entry:
    logic: AND
    conditions:
      - {indicator: r, operator: greater_than, value: 0}
"#, BTreeMap::new(), "regression(1) > 0");
}

#[test]
fn u36d_indicator_kvo_signal_parameter_preflight() {
    // One constructor-invalid parameter, through API/graph/legacy/watch-bot activation.
    assert_preflight_rejected(r#"
version: '1.1'
metadata: {name: KVO invalid signal}
strategy:
  id: kvo_invalid
  indicators:
    - id: kvo
      alias: k
      params: {fast: 34, slow: 55, signal: 0}
  entry:
    logic: AND
    conditions:
      - {indicator: k, operator: greater_than, value: 0}
"#, BTreeMap::new(), "kvo(34,55,0) > 0");
}
