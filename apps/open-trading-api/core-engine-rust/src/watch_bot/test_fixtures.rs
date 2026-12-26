//! Shared watch-bot test fixtures: strategy documents, fills, costs, temp roots.
use crate::parser::{self, KisStrategy};
use crate::state::EngineState;
use crate::watch_bot::WatchBotJobConfig;
use std::collections::BTreeMap;
use serde_json::{json, Value};
use crate::test_temp::TestTempDir;
use crate::watch_bot::WatchBotFill;

pub(crate) fn direct_stop_doc(percent: Option<f64>, basis: Option<&str>) -> KisStrategy {
    let doc = serde_json::json!({
        "metadata": {"name": "t127x130"},
        "strategy": {"id": "t127x130", "indicators": [],
            "entry": {"logic": "AND", "conditions": [{"indicator": "close", "operator": "greater_than", "value": 0}]}},
        "risk": {"stop_loss": {"enabled": true, "percent": 2.0, "basis": "equity_pct"}}
    });
    let mut strategy =
        crate::parser::parse_yaml_str(&serde_yaml::to_string(&doc).unwrap()).unwrap();
    let stop = strategy.risk.as_mut().unwrap().stop_loss.as_mut().unwrap();
    stop.percent = percent;
    stop.basis = basis.map(str::to_string);
    strategy
}

pub(crate) fn fill_at(status: &str, timestamp: &str) -> WatchBotFill {
    WatchBotFill {
        id: "f".into(),
        timestamp: timestamp.into(),
        stock_code: "AAPL".into(),
        side: "BUY".into(),
        order_id: Some("o".into()),
        signal_key: Some("s".into()),
        order_type: Some("limit".into()),
        submitted_quantity: Some(10),
        remaining_quantity: Some(10),
        reconciliation_status: Some(status.into()),
        order_session: Some("regular".into()),
        venue: Some("NASD".into()),
        ..Default::default()
    }
}

pub(crate) fn costs() -> super::cost_schedule::JobCostPolicy {
    super::cost_schedule::JobCostPolicy::explicit(0.0, 0.0, 0.0)
}

pub(crate) fn isolated_path(label: &str) -> TestTempDir {
    TestTempDir::new(&format!("mytradingdesk-{label}"))
}

pub(crate) fn assert_preflight_rejected(yaml: &str, overrides: BTreeMap<String, Value>, native: &str) {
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
    assert_eq!(super::decision::validate_session_activation(&state, &config).unwrap_err(), error);
    config.builder_state = Some(builder);
    assert_eq!(super::decision::validate_session_activation(&state, &config).unwrap_err(), graph_error);
    println!("{}: WTS graph/legacy/custom/watch-bot rejected before execution: {error}", indicator.id);
    drop(state);
}
