//! SPL-S7b U11 gaps on the WTS side: contract fixtures F06 (daily MA actual bars), F12 (risk exits)
//! and F13 (auxiliary series cursor) through the watch-bot plan builder and graph evaluator.
use super::*;
use crate::graph_runtime::model::{build_plan_from_strategy, validate_daily_moving_average_periods_with_bars};
use crate::parser;
use serde_json::json;

fn fixture(name: &str) -> String {
    std::fs::read_to_string(
        std::path::Path::new(env!("CARGO_MANIFEST_DIR"))
            .join("../../../contracts/strategy/fixtures")
            .join(name),
    )
    .unwrap()
}

/// F06: params/overrides and auxiliary daily scope use the actual eligible bars.
#[test]
fn u11_wts_f06_daily_ma_limit() {
    let yaml = fixture("F06-daily-ma-limit.wts.kis.yaml");
    let strategy = parser::parse_yaml_str(&yaml).unwrap();
    let document: Value = serde_yaml::from_str(&yaml).unwrap();
    let defaults = build_plan_from_strategy(&strategy, &BTreeMap::new()).unwrap().unwrap();
    let counts = std::collections::HashMap::from([(RuntimeSeriesRef::new("self", "1d"), 265)]);
    assert_eq!(defaults.params["p"], json!(265));
    validate_daily_moving_average_periods_with_bars(&defaults, "1d", &counts).unwrap();
    let overrides = serde_json::from_value(document["metadata"]["u4"]["overrides"].clone()).unwrap();
    let overridden = build_plan_from_strategy(&strategy, &overrides).unwrap().unwrap();
    assert_eq!(overridden.params["p"], json!(266));
    assert!(validate_daily_moving_average_periods_with_bars(&overridden, "1d", &counts)
        .unwrap_err().contains("봉 부족(확보 265봉)"));
    let check = |p: i64, tf: &str, base: &str, count: usize| {
        let overrides = BTreeMap::from([("p".into(), json!(p)), ("tf".into(), json!(tf))]);
        let plan = build_plan_from_strategy(&strategy, &overrides).unwrap().unwrap();
        let counts = std::collections::HashMap::from([(crate::graph_runtime::model::RuntimeSeriesRef::new("self", "1d"), count)]);
        validate_daily_moving_average_periods_with_bars(&plan, base, &counts)
    };
    assert!(check(0, "context", "1d", 265).unwrap_err().contains("기간은 1 이상의 정수여야 합니다"));
    assert!(check(241, "1d", "15m", 240).unwrap_err().contains("봉 부족(확보 240봉)"));
    check(241, "context", "15m", 0).unwrap();
}

/// F12: risk exits synthesized into the watch-bot graph sell on the fixture bar; removed 1.1
/// keys are rejected with the fixture error. Trailing stop (1.2 protect module) is WTS harness A
/// (`watch_bot::protect_ledger_tests`); sizing/job-policy cases are the job layer, not this graph.
#[test]
fn u11_wts_f12_risk_exits() {
    let spec: Value = serde_json::from_str(&fixture("F12-risk-policy.wts.json")).unwrap();
    let mut checked = 0;
    for case in spec["cases"].as_array().unwrap() {
        let id = case["id"].as_str().unwrap();
        if !matches!(id, "stop_loss" | "take_profit" | "break_even" | "adaptive_exit" | "regime_guard") {
            continue;
        }
        checked += 1;
        let mut doc = spec["base_document"].clone();
        doc["risk"] = case["risk"].clone();
        let parsed = parser::parse_yaml_str(&serde_yaml::to_string(&doc).unwrap());
        if let Some(error) = case["error"].as_str() {
            assert_eq!(parsed.unwrap_err().to_string(), error, "{id}");
            continue;
        }
        let plan = build_plan_from_strategy(&parsed.unwrap(), &BTreeMap::new()).unwrap().unwrap();
        let prices: Vec<f64> = case["prices"].as_array().unwrap().iter().map(|p| p.as_f64().unwrap()).collect();
        // The runtime seeds position_state = flat for flat rows (state::sync_builtin_state_from_price).
        let mut row = WatchBotStockRuntime::default();
        row.graph_state = BTreeMap::from([("position_state".into(), json!("flat"))]);
        let (mut candles, mut trades) = (Vec::new(), Vec::new());
        for (i, close) in prices.iter().enumerate() {
            candles.push(Candle::new(i as i64 * 60, *close, *close, *close, *close, 1000.0));
            if let Some(peak) = row.graph_state.get_mut("highest_since_entry") {
                *peak = json!(peak.as_f64().unwrap().max(*close));
            }
            let signal = evaluate_graph_plan(&plan, &row, &candles).unwrap();
            match signal.action {
                Action::Buy if trades.is_empty() => {
                    row.graph_state = BTreeMap::from([
                        ("position_state".into(), json!("in_position")),
                        ("entry_price".into(), json!(close)),
                        ("highest_since_entry".into(), json!(close)),
                    ]);
                    trades.push((i, "Buy", signal.reason));
                }
                Action::Sell if !trades.is_empty() => {
                    trades.push((i, "Sell", signal.reason));
                    break;
                }
                _ => {}
            }
        }
        let expected = case["expected_trades"].as_array().unwrap();
        assert_eq!(trades.len(), expected.len(), "{id}: {trades:?}");
        for ((index, direction, got), want) in trades.iter().zip(expected) {
            assert_eq!(*index as i64, want["index"].as_i64().unwrap(), "{id}");
            assert_eq!(*direction, want["direction"].as_str().unwrap(), "{id}");
            // Contract ③ reasons for direct risk -> SELL (semantics.md 「같은 봉 우선순위」).
            let reason = match (id, *direction) {
                ("stop_loss", "Sell") => "STOP_LOSS",
                ("break_even", "Sell") => "BREAK_EVEN",
                _ => want["reason"].as_str().unwrap(),
            };
            assert_eq!(got, reason, "{id}");
        }
        println!("U11_WTS_F12 {id}: {trades:?}");
    }
    assert_eq!(checked, 5);
}

/// F13 on the WTS evaluator (no replay flag): (case, probe, actual, expected) per probe.
fn f13_probes() -> Vec<(String, usize, Value, Value)> {
    let spec: Value = serde_json::from_str(&fixture("F13-series.json")).unwrap();
    let mut rows = vec![];
    for case in spec["cases"].as_array().unwrap() {
        let mut document = spec["strategy"].clone();
        for stage in ["entry", "exit"] {
            document["strategy"][stage]["conditions"][0]["series_target"] = case["target"].clone();
            document["strategy"][stage]["conditions"][0]["series_timeframe"] = case["timeframe"].clone();
        }
        let strategy = parser::parse_yaml_str(&serde_yaml::to_string(&document).unwrap()).unwrap();
        let plan = build_plan_from_strategy(&strategy, &BTreeMap::new()).unwrap().unwrap();
        // Source bars are stamped at their visible time, as the WTS history loader supplies them.
        let source: Vec<Candle> = case["bars"]
            .as_array()
            .unwrap()
            .iter()
            .map(|r| {
                let v: Vec<f64> = r["ohlcv"].as_array().unwrap().iter().map(|x| x.as_f64().unwrap()).collect();
                Candle::new(r["visible_at"].as_i64().unwrap(), v[0], v[1], v[2], v[3], v[4])
            })
            .collect();
        let context = RuntimeSeriesContext {
            base_timeframe: "15m".into(),
            series: HashMap::from([(
                RuntimeSeriesRef::new(case["target"].as_str().unwrap(), case["timeframe"].as_str().unwrap()),
                source.clone(),
            )]),
            ..Default::default()
        };
        let mut base = vec![];
        for (i, stamp) in case["probes"].as_array().unwrap().iter().enumerate() {
            let ts = stamp.as_i64().unwrap();
            base.push(Candle::new(ts, 999., 999., 999., 999., 1000.));
            let cache = build_indicator_cache(&plan, &base, Some(&context));
            let signals = ["entry", "exit"].map(|stage| {
                let node = plan.nodes.values().find(|n| n.id.ends_with(&format!("{stage}_condition_1"))).unwrap();
                evaluate_scoped_condition_node(node, &plan, &base, &cache, &BTreeMap::new(), Some(&context), &BTreeMap::new(), None)
                    .unwrap()
            });
            let value = cache["aux_volume"].last().copied().filter(|v| v.is_finite());
            let actual = json!({"source_ts": source.iter().filter(|r| r.ts <= ts).next_back().map(|r| r.ts), "value": value, "signals": signals});
            rows.push((case["id"].as_str().unwrap().to_string(), i, actual, case["expected"][i].clone()));
        }
    }
    rows
}

/// F13: source bar, indicator value and the `last_closed` entry signal match every probe.
#[test]
fn u11_wts_f13_series_last_closed() {
    let rows = f13_probes();
    assert_eq!(rows.len(), 18);
    for (id, i, actual, expected) in &rows {
        for key in ["source_ts", "value"] {
            assert_eq!(actual[key], expected[key], "{id} probe {i} {key}");
        }
        assert_eq!(actual["signals"][0], expected["signals"][0], "{id} probe {i} entry(last_closed)");
    }
}

/// F13 exit counts completed auxiliary bars, including probes between source closes.
#[test]
fn u11_wts_f13_series_closed_offset() {
    let mismatched: Vec<_> = f13_probes()
        .into_iter()
        .filter(|(_, _, actual, expected)| actual["signals"][1] != expected["signals"][1])
        .map(|(id, i, actual, expected)| format!("{id} probe {i}: wts={} contract={}", actual["signals"][1], expected["signals"][1]))
        .collect();
    assert!(mismatched.is_empty(), "{mismatched:#?}");
}

#[test]
fn swint2_closed_offset_zero_matches_graph_and_staged_paths() {
    let candles: Vec<_> = [100., 300., 100.].into_iter().enumerate()
        .map(|(i, close)| Candle::new(i as i64 * 60, close, close, close, close, 1.)).collect();
    for (offset, expected) in [(0, true), (1, true), (2, false)] {
        let yaml = format!("metadata:\n  name: offset parity\nstrategy:\n  id: offset_parity\n  entry:\n    conditions:\n      - indicator: price\n        operator: greater_than\n        value: 200\n        candle_reference: closed_offset\n        candle_offset_bars: {offset}\n");
        let strategy = parser::parse_yaml_str(&yaml).unwrap();
        let plan = build_plan_from_strategy(&strategy, &BTreeMap::new()).unwrap().unwrap();
        let row = WatchBotStockRuntime {
            graph_state: BTreeMap::from([("position_state".into(), json!("flat"))]),
            ..Default::default()
        };
        let graph = evaluate_graph_plan(&plan, &row, &candles).unwrap();
        assert_eq!(matches!(graph.action, Action::Buy), expected, "graph offset={offset}");
        let (entry, _) = crate::strategy::conditions_from_strategy(&strategy).unwrap();
        assert_eq!(crate::dsl::eval_condition(&entry.unwrap(), &candles), Some(expected), "YAML staged offset={offset}");
        let builder = json!({"entry":{"logic":"AND","conditions":[{
            "left":{"type":"price","priceField":"close"},"operator":"greater_than",
            "right":{"type":"value","value":200},
            "candleScope":{"reference":"closed_offset","offsetBars":offset}
        }]}});
        let (entry, _) = crate::strategy::conditions_from_builder_state(&builder).unwrap();
        assert_eq!(crate::dsl::eval_condition(&entry.unwrap(), &candles), Some(expected), "builder staged offset={offset}");
    }
}

#[test]
fn u11_wts_auxiliary_offset_boundaries() {
    let yaml = "metadata:\n  name: auxiliary offset boundary\nstrategy:\n  id: aux_offset\n  indicators:\n    - id: sma\n      alias: average\n      params: {period: 2}\n  entry:\n    conditions:\n      - indicator: average\n        operator: crosses_above\n        value: 225\n        series_target: kospi\n        series_timeframe: 1d\n        candle_reference: closed_offset\n        candle_offset_bars: 1\n";
    let plan = build_plan_from_strategy(&parser::parse_yaml_str(yaml).unwrap(), &BTreeMap::new()).unwrap().unwrap();
    let source: Vec<_> = [(10, 100.), (20, 200.), (30, 300.), (40, 400.), (50, 900.)]
        .into_iter().map(|(ts, c)| Candle::new(ts, c, c, c, c, 1.)).collect();
    let base: Vec<_> = [(41, 10.), (42, 20.), (43, 30.)]
        .into_iter().map(|(ts, c)| Candle::new(ts, c, c, c, c, 1.)).collect();
    let wanted = RuntimeSeriesRef::new("kospi", "1d");
    let context = RuntimeSeriesContext {
        base_timeframe: "15m".into(),
        series: HashMap::from([(wanted.clone(), source.clone())]),
        ..Default::default()
    };
    let evaluate = |plan: &RuntimeGraphPlan, context: Option<&RuntimeSeriesContext>| {
        let row = WatchBotStockRuntime {
            graph_state: BTreeMap::from([("position_state".into(), json!("flat"))]),
            ..Default::default()
        };
        matches!(evaluate_graph_plan_with_context(plan, &row, &base, context, &BTreeMap::new()).unwrap().action, Action::Buy)
    };
    // Offset 1 crosses on source bar 30 (SMA 250, previous 150), not on base bar 42.
    // The future source row 50 must not advance the cursor.
    assert!(evaluate(&plan, Some(&context)));
    assert_eq!(entry_observed_input_slots_for_series(&plan, "15m", &base, &wanted, &source).unwrap(),
        BTreeSet::from([10, 20, 30]));
    let mut prior = plan.clone();
    prior.nodes.get_mut("legacy_entry_condition_1").unwrap().data.insert("candle_offset_bars".into(), json!(2));
    assert!(!evaluate(&prior, Some(&context)));
    assert!(!evaluate(&plan, None));
    let mut short = context.clone();
    short.series.insert(wanted, source[..1].to_vec());
    assert!(!evaluate(&plan, Some(&short)));

    // The base-series cursor remains latest-offset; last_closed/forming remain latest.
    let mut local = plan.clone();
    let condition = local.nodes.get_mut("legacy_entry_condition_1").unwrap();
    condition.data.extend(serde_json::from_value::<Map<String, Value>>(json!({
        "left_type": "price", "left_price_field": "close",
        "series_target": "self", "series_timeframe": "context",
        "left_series_target": "self", "left_series_timeframe": "context",
        "operator": "greater_than", "right_value": 15
    })).unwrap());
    for (reference, offset, expected) in [
        ("closed_offset", 1, true), ("closed_offset", 2, false),
        ("last_closed", 2, true), ("forming", 2, true),
    ] {
        let node = local.nodes.get_mut("legacy_entry_condition_1").unwrap();
        node.data.insert("candle_reference".into(), json!(reference));
        node.data.insert("candle_offset_bars".into(), json!(offset));
        assert_eq!(evaluate(&local, Some(&context)), expected, "{reference} {offset}");
    }
}
