use super::*;
use serde_json::json;

fn fixture(name: &str) -> String {
    std::fs::read_to_string(std::path::Path::new(env!("CARGO_MANIFEST_DIR"))
        .join(format!("../../../contracts/strategy/fixtures/{name}.kis.yaml"))).unwrap()
}

#[test]
fn param_nested_state_and_location_contract() {
    let mut doc: Value = serde_yaml::from_str(&fixture("F03-param-resolution")).unwrap();
    doc["strategy"]["state"] = serde_yaml::from_str("variables: [{name: memo, initial_value: {values: ['$p', '$enabled']}}]").unwrap();
    doc["strategy"]["graph"] = serde_yaml::from_str("nodes: [{id: write, kind: state, data: {state_action: write, variable: memo, write_expression: '$p'}}]").unwrap();
    let strategy = crate::parser::parse_yaml_str(&serde_yaml::to_string(&doc).unwrap()).unwrap();
    let (resolved, params) = resolve(&strategy, &BTreeMap::new()).unwrap();
    assert_eq!(params["enabled"], json!(true));
    assert_eq!(resolved.strategy.graph.as_ref().unwrap().nodes[0].data["write_expression"].as_str(), Some("10"));
    let initial = resolved.strategy.state.unwrap().variables[0].initial_value.clone().unwrap();
    assert_eq!(initial["values"][0].as_i64(), Some(10));
    assert_eq!(initial["values"][1].as_bool(), Some(true));
    assert_eq!(resolved.metadata.description.as_deref(), Some("$p is display text, not interpolation"));
    doc["strategy"]["entry"]["conditions"][0]["output"] = Value::String("$p".into());
    assert!(crate::parser::parse_yaml_str(&serde_yaml::to_string(&doc).unwrap()).unwrap_err().to_string().contains("PARAM_REFERENCE_INVALID"));
}

#[test]
fn f03_nested_state_interpolation_uses_overrides() {
    let strategy = crate::parser::parse_yaml_str(&fixture("F03-param-resolution")).unwrap();
    let overrides: BTreeMap<String, Json> = serde_json::from_value(json!({
        "p": 21, "kind": "ema", "threshold": 42, "enabled": false, "tf": "15m", "offset": 1
    })).unwrap();
    let (resolved, _) = resolve(&strategy, &overrides).unwrap();
    let initial = resolved.strategy.state.unwrap().variables[0].initial_value.clone().unwrap();
    assert_eq!(serde_json::to_value(&initial).unwrap(), json!([42, {"enabled": false}]));
    // Indicator params no longer carry a nested list: only the typed period remains.
    let ind = &resolved.strategy.indicators.as_ref().unwrap()[0];
    assert_eq!(ind.id, "ema");
    assert!(ind.params.keys().all(|k| k == "period"));
}

// The frontend renders and round-trips these same rows; compare against real binding
// and public plan construction, not a second implementation of the Rust rules.
#[test]
fn builder_f9_shared_reference_table() {
    let rows: Vec<Json> = serde_json::from_str(include_str!(
        "../../frontend-shared/src/strategy/param-ref-cases.json"
    )).unwrap();
    for row in rows {
        let id = row["id"].as_str().unwrap();
        if row["f10"] == true { check_f10_row(&row); continue; }
        let location = row["location"].as_str().unwrap();
        let mut condition = json!({"indicator": row["left"], "operator": "equals", "compare_to": row.get("right").cloned().unwrap_or(json!(20))});
        let mut indicator = json!({"id": "bollinger", "alias": "bands", "params": {"period": 20, "std": 2}, "output": "middle"});
        match location {
            "id" => { indicator["id"] = json!("$r"); indicator["output"] = json!("value"); indicator["params"] = json!({"period": 20}); }
            "params.period" => indicator["params"]["period"] = json!("$r"),
            key => condition[key] = json!("$r"),
        }
        if let Some(output) = row.get("output") { condition["compare_output"] = output.clone(); }
        if location == "candle_offset_bars" { condition["candle_reference"] = json!("closed_offset"); }
        let doc = json!({"version": "1.2", "metadata": {"name": "F9"}, "strategy": {
            "id": "f9", "builder_mode": "stage_builder",
            "params": if row["default"].is_null() { json!({}) } else { json!({"r": {"default": row["default"]}}) },
            "indicators": if row["noIndicators"] == true { json!([]) } else { json!([indicator]) },
            "entry": {"logic": "AND", "conditions": [condition]}
        }});
        let strategy = crate::parser::parse_yaml_str(&serde_yaml::to_string(&doc).unwrap()).unwrap();
        let bound = resolve(&strategy, &BTreeMap::new());
        if row["status"] == "unresolved" {
            assert!(bound.unwrap_err().contains("PARAM_UNDEFINED"), "{id}");
            continue;
        }
        let plan = crate::graph_runtime::model::build_plan_from_strategy(&strategy, &BTreeMap::new());
        if row["status"] == "rejected" {
            assert!(plan.is_err(), "{id}: accepted {plan:?}");
            continue;
        }
        let (bound, _) = bound.unwrap_or_else(|error| panic!("{id}: {error}"));
        let plan = plan.unwrap_or_else(|error| panic!("{id}: {error}")).unwrap();
        let expected = row.get("expectedValue").unwrap_or(&row["default"]);
        match location {
            "id" => assert_eq!(bound.strategy.indicators.as_ref().unwrap()[0].id, expected.as_str().unwrap(), "{id}"),
            "params.period" => assert_eq!(serde_json::to_value(&bound.strategy.indicators.as_ref().unwrap()[0].params["period"]).unwrap(), *expected, "{id}"),
            "series_target" => assert_eq!(bound.strategy.entry.as_ref().unwrap().conditions[0].series_target.as_deref(), expected.as_str(), "{id}"),
            _ => {
                let node = plan.nodes.values().find(|node| node.kind == "condition" && node.data.get("mode").and_then(Json::as_str) == Some("condition")).unwrap();
                let prefix = if location == "indicator" { "left" } else { "right" };
                let kind = row["kind"].as_str().unwrap();
                let (engine_kind, field) = match kind {
                    "number" | "string" | "boolean" => ("value", "value"),
                    "indicator" => ("indicator", "indicator_alias"),
                    "price" => ("price", "price_field"),
                    "fundamental" => ("fundamental", "fundamental_field"),
                    "session" => ("session", "session_field"),
                    "event" => ("event", "event_field"),
                    other => panic!("{id}: unexpected kind {other}"),
                };
                assert_eq!(node.data[&format!("{prefix}_type")], json!(engine_kind), "{id}");
                let expected = if matches!(kind, "fundamental" | "session" | "event") {
                    json!(expected.as_str().unwrap().split_once('.').unwrap().1)
                } else if kind == "indicator" && row.get("output").is_some() {
                    // Public planning lowers an output selection to a separate indicator node.
                    let alias = format!("{}:{}", expected.as_str().unwrap(), row["output"].as_str().unwrap());
                    let selected = plan.nodes.values().find(|n| n.data.get("alias") == Some(&json!(alias))).unwrap();
                    assert_eq!(selected.data["indicator_id"], json!("bollinger"), "{id}");
                    assert_eq!(selected.data["output"], row["output"], "{id}");
                    json!(alias)
                } else { expected.clone() };
                assert_eq!(node.data[&format!("{prefix}_{field}")], expected, "{id}");
                if let Some(output) = row.get("output") { assert_eq!(&node.data["right_output"], output, "{id}"); }
            }
        }
        println!("{id}: kind/value/acceptance match");
    }
}

fn check_f10_row(row: &Json) {
    let id = row["id"].as_str().unwrap();
    let location = row["location"].as_str().unwrap();
    let mut condition = json!({"indicator":"close", "operator":"equals", "compare_to":20});
    if let Some(fields) = row["condition"].as_object() { condition.as_object_mut().unwrap().extend(fields.clone()); }
    let mut indicator = json!({"id":"bollinger", "alias":"bands", "params":{"period":20,"std":2}, "output":"middle"});
    if let Some(fields) = row["indicator"].as_object() { indicator.as_object_mut().unwrap().extend(fields.clone()); }
    if location == "indicator_output" { indicator["output"] = row["raw"].clone(); }
    else if location == "id" { indicator["id"] = row["raw"].clone(); indicator["output"] = json!("value"); }
    else if let Some(key) = location.strip_prefix("params.") { indicator["params"][key] = row["raw"].clone(); }
    else { condition[location] = row["raw"].clone(); }
    let params: serde_json::Map<String, Json> = row["params"].as_object().into_iter().flatten().map(|(k,v)| (k.clone(), json!({"default":v}))).collect();
    let stage = row["stage"].as_str().unwrap_or("entry");
    let doc = json!({"version":"1.2", "metadata":{"name":"F10"}, "strategy": {
        "id":"f10", "builder_mode":"stage_builder", "params":params,
        "indicators":[indicator, {"id":"sma", "alias":"ma", "params":{"period":20}}],
        stage: {"logic":"AND", "conditions":[condition]}
    }});
    let parsed = crate::parser::parse_yaml_str(&serde_yaml::to_string(&doc).unwrap());
    let plan = parsed.as_ref().map_err(|e| e.to_string()).and_then(|s| crate::graph_runtime::model::build_plan_from_strategy(s, &BTreeMap::new()));
    if row["status"] == "rejected" {
        assert!(plan.is_err(), "{id}: engine accepted {plan:?}");
        println!("{id}: engine rejected"); return;
    }
    let plan = plan.unwrap_or_else(|e| panic!("{id}: {e}")).unwrap();
    let node = plan.nodes.values().find(|n| n.kind == "condition" && n.data.get("mode").and_then(Json::as_str) == Some("condition")).unwrap();
    if matches!(location, "indicator" | "compare_to") {
        let prefix = if location == "indicator" {"left"} else {"right"};
        let kind = row["kind"].as_str().unwrap();
        let (engine_kind, field) = match kind {
            "number" | "string" | "boolean" => ("value", "value"),
            "indicator" => ("indicator", "indicator_alias"),
            "fundamental" => ("fundamental", "fundamental_field"),
            "session" => ("session", "session_field"),
            other => panic!("{id}: unexpected {other}"),
        };
        let raw = &row["raw"];
        let expected = row.get("expectedValue").cloned().unwrap_or_else(|| {
            if let Some(name) = raw.as_str().and_then(|s| s.strip_prefix('$')) { row["params"][name].clone() }
            else if matches!(kind, "fundamental" | "session") { json!(raw.as_str().unwrap().split_once('.').unwrap().1) }
            else { raw.clone() }
        });
        assert_eq!(node.data[&format!("{prefix}_type")], json!(engine_kind), "{id}");
        assert_eq!(node.data[&format!("{prefix}_{field}")], expected, "{id}");
    } else if location == "candle_offset_bars" {
        let raw = &row["raw"];
        let value = if raw == "$r" { &row["params"]["r"] } else { raw };
        let expected = value.as_u64().map(|n| json!(n.max(1))).unwrap_or(value.clone());
        assert_eq!(node.data.get("candle_offset_bars").unwrap_or(&Json::Null), &expected, "{id}: graph offset");
    }
    println!("{id}: engine kind/value/acceptance match");
}
