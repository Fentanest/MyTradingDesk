//! #138 Slice B: indicator-on-indicator (`source`) goldens, fail-closed typo/type/source
//! checks and cumulative warm-up. Deterministic 40-bar series shared with the backtester.
use super::*;
use crate::graph_runtime::model::RuntimeGraphNode;
use serde_json::json;

fn golden_candles() -> Vec<Candle> {
    (0..40)
        .map(|i| {
            let close = 100.0 + i as f64 * 0.5 + (i % 5) as f64 * 0.8;
            Candle::new(
                86_400 * 1000 + i as i64 * 86_400,
                close - 0.2,
                close + 1.2,
                close - 0.9,
                close,
                1000.0 + (i % 7) as f64 * 500.0,
            )
        })
        .collect()
}

fn node(alias: &str, id: &str, output: &str, params: Value) -> RuntimeGraphNode {
    RuntimeGraphNode {
        id: format!("n_{alias}"),
        kind: "indicator".into(),
        title: alias.into(),
        data: Map::from_iter([
            ("indicator_id".into(), json!(id)),
            ("alias".into(), json!(alias)),
            ("output".into(), json!(output)),
            ("params".into(), params),
        ]),
    }
}

fn plan_of(nodes: Vec<RuntimeGraphNode>) -> Result<RuntimeGraphPlan, String> {
    crate::graph_runtime::model::validate_indicator_sources(&nodes, &BTreeMap::new())?;
    for n in &nodes {
        let params = n.data["params"].as_object().unwrap().iter().map(|(k, v)| (k.clone(), v.clone())).collect();
        crate::c1_preparation::requirements::validate_u36_builder(
            n.data["indicator_id"].as_str().unwrap(), "value", &params, "x.params")?;
    }
    crate::graph_runtime::model::build_plan(
        "bar_close".into(), BTreeMap::new(), BTreeMap::new(), Default::default(), nodes, Vec::new(),
    )
    .ok_or_else(|| "no plan".to_string())
}

fn cache_of(nodes: Vec<RuntimeGraphNode>) -> HashMap<String, Vec<f64>> {
    let plan = plan_of(nodes).unwrap();
    build_indicator_cache(&plan, &golden_candles(), None)
}

fn close() -> Vec<f64> { golden_candles().iter().map(|c| c.close).collect() }

fn assert_close(actual: f64, expected: f64, what: &str) {
    println!("GOLDEN {what} = {actual:.12}");
    assert!((actual - expected).abs() <= 1e-9, "{what}: {actual:.12} != {expected:.12}");
}

/// Reference: run `f` on the tail of `parent` starting at its first finite bar.
fn on_tail(parent: &[f64], f: impl Fn(&[f64]) -> Vec<f64>) -> Vec<f64> {
    let start = parent.iter().position(|v| v.is_finite()).unwrap();
    let mut out = vec![f64::NAN; parent.len()];
    out[start..].copy_from_slice(&f(&parent[start..]));
    out
}

#[test]
fn chained_series_match_independent_references() {
    let c = golden_candles();
    let rsi14 = crate::indicators::rsi(&close(), 14);
    let cache = cache_of(vec![
        node("r", "rsi", "value", json!({"period": 14})),
        node("sma_r", "sma", "value", json!({"period": 9, "source": "r"})),
        node("ema_r", "ema", "value", json!({"period": 9, "source": "r"})),
        node("obv", "obv", "value", json!({})),
        node("ema_obv", "ema", "value", json!({"period": 10, "source": "obv"})),
        node("ema_hlc3", "ema", "value", json!({"period": 10, "source": "hlc3"})),
        node("sma_vol", "sma", "value", json!({"period": 10, "source": "volume"})),
        node("bb_upper", "bollinger", "upper", json!({"period": 10, "std": 2.0, "source": "r"})),
        node("bb_pb", "bollinger", "percent_b", json!({"period": 10, "std": 2.0, "source": "r"})),
        node("sma5_r", "sma", "value", json!({"period": 5, "source": "r"})),
        node("ema_sma5", "ema", "value", json!({"period": 5, "source": "sma5_r"})),
    ]);
    // Independent references.
    let sma_r = on_tail(&rsi14, |v| crate::indicators::sma(v, 9));
    let ema_r = on_tail(&rsi14, |v| crate::indicators::ema(v, 9));
    assert_eq!(cache["sma_r"].iter().position(|v| v.is_finite()), Some(22));
    assert_eq!(cache["ema_r"].iter().position(|v| v.is_finite()), Some(22));
    for i in 0..40 {
        for (name, reference) in [("sma_r", &sma_r), ("ema_r", &ema_r)] {
            let (a, b) = (cache[name][i], reference[i]);
            assert!(a.to_bits() == b.to_bits() || (a - b).abs() <= 1e-12, "{name}[{i}] {a} != {b}");
        }
    }
    let obv = crate::indicators::obv(&close(), &c.iter().map(|x| x.volume).collect::<Vec<_>>());
    let ema_obv = on_tail(&obv, |v| crate::indicators::ema(v, 10));
    assert!((cache["ema_obv"][39] - ema_obv[39]).abs() <= 1e-9);
    let hlc3: Vec<f64> = c.iter().map(|x| (x.high + x.low + x.close) / 3.0).collect();
    assert!((cache["ema_hlc3"][39] - crate::indicators::ema(&hlc3, 10)[39]).abs() <= 1e-12);
    let vol: Vec<f64> = c.iter().map(|x| x.volume).collect();
    assert!((cache["sma_vol"][39] - crate::indicators::sma(&vol, 10)[39]).abs() <= 1e-12);
    let bb = on_tail(&rsi14, |v| crate::indicators::bbands(v, 10, 2.0).upper);
    assert!((cache["bb_upper"][39] - bb[39]).abs() <= 1e-12);
    let pb = on_tail(&rsi14, |v| crate::indicators::bb_percent_b(v, 10, 2.0));
    assert!((cache["bb_pb"][39] - pb[39]).abs() <= 1e-12);
    let sma5 = on_tail(&rsi14, |v| crate::indicators::sma(v, 5));
    let ema_sma5 = on_tail(&sma5, |v| crate::indicators::ema(v, 5));
    assert!((cache["ema_sma5"][39] - ema_sma5[39]).abs() <= 1e-12);
    for (w, a, i) in LABELS { println!("GV {w} {a}[{i}] = {:.12}", cache[*a][*i]); }
    // Pinned goldens (12 decimals; shared with the backtester within 1e-9).
    for (what, actual, expected) in GOLDENS.iter().map(|(w, series, i, e)| (*w, cache[*series][*i], *e)) {
        assert_close(actual, expected, what);
    }
}

const LABELS: &[(&str, &str, usize)] = &[
    ("sma_rsi14_9_first", "sma_r", 22), ("sma_rsi14_9", "sma_r", 39),
    ("ema_rsi14_9_first", "ema_r", 22), ("ema_rsi14_9", "ema_r", 39),
    ("ema_obv_10", "ema_obv", 39), ("ema_hlc3_10", "ema_hlc3", 39), ("sma_vol_10", "sma_vol", 39),
    ("bb_rsi_upper", "bb_upper", 39), ("bb_rsi_percent_b", "bb_pb", 39), ("ema_sma_rsi_3step", "ema_sma5", 39),
];

const GOLDENS: &[(&str, &str, usize, f64)] = &[
    ("sma_rsi14_9[22]", "sma_r", 22, 68.750200208152),
    ("sma_rsi14_9[39]", "sma_r", 39, 67.224490049586),
    ("ema_rsi14_9[22]", "ema_r", 22, 68.750200208152),
    ("ema_rsi14_9[39]", "ema_r", 39, 67.708233782323),
    ("ema_obv_10[39]", "ema_obv", 39, 52223.65365831859),
    ("ema_hlc3_10[39]", "ema_hlc3", 39, 119.264834939798),
    ("sma_vol_10[39]", "sma_vol", 39, 2500.0),
    ("bb_rsi_upper[39]", "bb_upper", 39, 72.546423315484),
    ("bb_rsi_percent_b[39]", "bb_pb", 39, 0.831214165329),
    ("ema_sma5_rsi_3step[39]", "ema_sma5", 39, 66.753130324337),
];

#[test]
fn unchained_source_close_is_unchanged() {
    let cache = cache_of(vec![
        node("plain", "sma", "value", json!({"period": 9})),
        node("explicit", "sma", "value", json!({"period": 9, "source": "close"})),
    ]);
    assert_eq!(
        cache["plain"].iter().map(|v| v.to_bits()).collect::<Vec<_>>(),
        cache["explicit"].iter().map(|v| v.to_bits()).collect::<Vec<_>>()
    );
}

#[test]
fn missing_source_and_cycles_fail_closed() {
    let missing = plan_of(vec![node("a", "sma", "value", json!({"period": 3, "source": "nonexistent"}))]).unwrap_err();
    assert!(missing.starts_with("INDICATOR_SOURCE_INVALID: "), "{missing}");
    assert!(missing.contains("지표 'a'의 입력 원천 'nonexistent'을(를) 찾을 수 없습니다"), "{missing}");
    for nodes in [
        vec![node("a", "sma", "value", json!({"period": 3, "source": "a"}))],
        vec![
            node("a", "sma", "value", json!({"period": 3, "source": "b"})),
            node("b", "ema", "value", json!({"period": 3, "source": "a"})),
        ],
    ] {
        let err = plan_of(nodes).unwrap_err();
        assert!(err.starts_with("INDICATOR_SOURCE_CYCLE: 지표 입력 원천(source) 순환 참조가 감지되었습니다: "), "{err}");
    }
}

#[test]
fn source_on_unsupported_indicator_is_unknown_key() {
    let err = plan_of(vec![node("a", "atr", "value", json!({"period": 3, "source": "close"}))]).unwrap_err();
    assert!(err.starts_with("UNKNOWN_EXECUTION_KEY: "), "{err}");
}

#[test]
fn typo_and_bad_types_rejected_on_every_entry_path() {
    let yaml = |params: &str| format!(r#"
version: "1.0"
metadata: {{name: t, description: t}}
strategy:
  id: t
  category: trend
  indicators:
    - {{id: sma, alias: fast, params: {params}}}
  entry:
    logic: AND
    conditions:
      - {{indicator: fast, operator: greater_than, value: 1}}
  exit:
    logic: OR
    conditions:
      - {{indicator: fast, operator: less_than, value: 1}}
"#);
    for (params, code) in [
        ("{peroid: 20}", "UNKNOWN_EXECUTION_KEY"),
        ("{period: abc}", "INDICATOR_PARAMETER_INVALID"),
        ("{period: true}", "INDICATOR_PARAMETER_INVALID"),
        ("{period: null}", "INDICATOR_PARAMETER_INVALID"),
        ("{period: ''}", "INDICATOR_PARAMETER_INVALID"),
    ] {
        let text = yaml(params);
        let report = crate::strategy_import_validate::validate_import_yaml(&text);
        assert!(!report.valid && report.errors.iter().any(|e| e.starts_with(code)), "{params}: {:?}", report.errors);
        let strategy = crate::parser::parse_yaml_str(&text).unwrap();
        let plan = crate::graph_runtime::model::build_plan_from_strategy(&strategy, &BTreeMap::new());
        let perr = plan.unwrap_err();
        // Plain text in a numeric slot is stopped one step earlier by parameter binding.
        assert!(perr.starts_with(code) || perr.starts_with("PARAM_TYPE_MISMATCH"), "{params}: {perr}");
        let exec = crate::strategy::build_strategy_execution(&strategy, &BTreeMap::new());
        assert!(exec.is_err(), "{params}");
    }
    let ok = yaml("{period: 20, source: hlc3}");
    assert!(crate::strategy_import_validate::validate_import_yaml(&ok).valid);
}

#[test]
fn cumulative_warmup_sums_the_chain() {
    let plan = plan_of(vec![
        node("r", "rsi", "value", json!({"period": 14})),
        node("s", "sma", "value", json!({"period": 9, "source": "r"})),
    ])
    .unwrap();
    let bars = |alias: &str| {
        let n = plan.nodes.values().find(|n| n.data["alias"] == json!(alias)).unwrap();
        crate::c1_preparation::preparation::node_requirement(n, &plan, 0).unwrap().bars
    };
    assert_eq!(bars("r"), 15);
    assert_eq!(bars("s"), 15 + 9 - 1);
    assert_eq!(bars("s"), 23);
}

#[test]
fn benchmark_parent_and_scope_mismatch_fail_closed() {
    let beta = plan_of(vec![
        node("b", "beta", "value", json!({"period": 20})),
        node("s", "sma", "value", json!({"period": 3, "source": "b"})),
    ]).unwrap_err();
    assert!(beta.starts_with("INDICATOR_SOURCE_INVALID: ") && beta.contains("벤치마크 지표('b')"), "{beta}");
    let mut parent = node("r", "rsi", "value", json!({"period": 14}));
    parent.data.insert("series_timeframe".into(), json!("15m"));
    let mut child = node("s", "sma", "value", json!({"period": 3, "source": "r"}));
    child.data.insert("series_timeframe".into(), json!("1h"));
    let err = plan_of(vec![parent.clone(), child]).unwrap_err();
    assert!(err.contains("대상·주기가 다릅니다"), "{err}");
    // Same scope, or an unscoped parent reached only through the child, stays valid.
    let mut same = node("s", "sma", "value", json!({"period": 3, "source": "r"}));
    same.data.insert("series_timeframe".into(), json!("15m"));
    assert!(plan_of(vec![parent, same]).is_ok());
    let unscoped = node("r2", "rsi", "value", json!({"period": 14}));
    let mut c2 = node("s2", "sma", "value", json!({"period": 3, "source": "r2"}));
    c2.data.insert("series_timeframe".into(), json!("15m"));
    assert!(plan_of(vec![unscoped, c2]).is_ok());
}

#[test]
fn chained_source_over_investor_flow_computes_ema_over_flow_series() {
    let rows = super::investor_flow_tests::rows();
    let candles: Vec<Candle> = rows
        .iter()
        .map(|row| {
            let naive = chrono::NaiveDateTime::parse_from_str(
                &format!("{}0000", row.date), "%Y%m%d%H%M",
            )
            .unwrap();
            Candle::new(crate::candle_time::kst_naive_to_epoch(naive), 1.0, 1.0, 1.0, 1.0, 1.0)
        })
        .collect();
    let plan = plan_of(vec![
        node("flow", "foreign_net_buy", "value", json!({"period": 1})),
        node("ema_flow", "ema", "value", json!({"period": 3, "source": "flow"})),
    ])
    .unwrap();
    let context = RuntimeSeriesContext {
        base_timeframe: "1d".into(),
        market: Some(crate::indicator_context::EvalMarket::new(false)),
        investor_flow: Some(rows),
        ..Default::default()
    };
    let cache = build_indicator_cache(&plan, &candles, Some(&context));
    assert!(cache["flow"].iter().all(|v| v.is_finite()));
    let flow = &cache["flow"];
    let expected = crate::indicators::ema(flow, 3);
    for i in 0..candles.len() {
        let (actual, want) = (cache["ema_flow"][i], expected[i]);
        assert!(
            actual.to_bits() == want.to_bits() || (actual - want).abs() <= 1e-12,
            "ema_flow[{i}] {actual} != {want}"
        );
    }
    assert!(cache["ema_flow"].last().unwrap().is_finite());
}
