//! #138 Slice C: KR investor net-buy indicators — golden values, no look-ahead,
//! fail-closed without rows. Rows mimic KIS `FHPTJ04160001` (million KRW / shares).
use super::*;
use crate::graph_runtime::model::{RuntimeGraphNode, RuntimeInvestorFlowRow};
use serde_json::json;

const DAYS: [&str; 10] = [
    "20260601", "20260602", "20260603", "20260604", "20260605",
    "20260608", "20260609", "20260610", "20260611", "20260612",
];
/// Foreign net-buy amounts (million KRW): idx1 negative, idx5 zero, idx6..9 positive.
const FOREIGN: [f64; 10] = [10.0, -20.0, 30.0, 40.0, 50.0, 0.0, 50.0, 60.0, 70.0, 80.0];

pub(super) fn rows() -> Vec<RuntimeInvestorFlowRow> {
    DAYS.iter().zip(FOREIGN).map(|(date, v)| RuntimeInvestorFlowRow {
        date: date.to_string(),
        foreign_value: v,
        foreign_qty: v * 10.0,
        inst_value: -v,
        inst_qty: -v * 10.0,
        retail_value: v * 2.0,
        retail_qty: v * 20.0,
    }).collect()
}

fn kst_ts(date: &str, hhmm: &str) -> i64 {
    let naive = chrono::NaiveDateTime::parse_from_str(&format!("{date}{hhmm}"), "%Y%m%d%H%M").unwrap();
    crate::candle_time::kst_naive_to_epoch(naive)
}

fn plan_for(id: &str, output: &str, period: f64) -> RuntimeGraphPlan {
    let node = RuntimeGraphNode {
        id: "flow".into(),
        kind: "indicator".into(),
        title: id.into(),
        data: Map::from_iter([
            ("indicator_id".into(), json!(id)),
            ("alias".into(), json!("flow")),
            ("output".into(), json!(output)),
            ("params".into(), json!({"period": period})),
        ]),
    };
    crate::graph_runtime::model::build_plan(
        "bar_close".into(), BTreeMap::new(), BTreeMap::new(), Default::default(), vec![node], Vec::new(),
    ).unwrap()
}

fn series(id: &str, output: &str, period: f64, candles: &[Candle], timeframe: &str, flow: Option<Vec<RuntimeInvestorFlowRow>>) -> Vec<f64> {
    let context = RuntimeSeriesContext {
        base_timeframe: timeframe.into(),
        market: Some(crate::indicator_context::EvalMarket::new(false)),
        investor_flow: flow,
        ..Default::default()
    };
    build_indicator_cache(&plan_for(id, output, period), candles, Some(&context))["flow"].clone()
}

fn daily_candles() -> Vec<Candle> {
    DAYS.iter().map(|d| Candle::new(kst_ts(d, "0000"), 1.0, 1.0, 1.0, 1.0, 1.0)).collect()
}

#[test]
fn golden_ten_session_foreign_net_buy() {
    let candles = daily_candles();
    let value = |p| series("foreign_net_buy", "value", p, &candles, "1d", Some(rows()));
    assert_eq!(value(1.0)[9], 80.0);
    assert_eq!(value(3.0)[9], 210.0);
    assert!(value(3.0)[1].is_nan(), "fewer than period rows is NaN");
    assert_eq!(series("foreign_net_buy", "qty", 3.0, &candles, "1d", Some(rows()))[9], 2100.0);
    let days = series("foreign_net_buy", "consecutive_days", 1.0, &candles, "1d", Some(rows()));
    assert_eq!((days[4], days[5], days[9]), (3.0, 0.0, 4.0));
    // The other two sides read their own columns.
    assert_eq!(series("inst_net_buy", "value", 1.0, &candles, "1d", Some(rows()))[9], -80.0);
    assert_eq!(series("retail_net_buy", "qty", 1.0, &candles, "1d", Some(rows()))[9], 1600.0);
    assert_eq!(series("inst_net_buy", "consecutive_days", 1.0, &candles, "1d", Some(rows()))[9], 0.0);
}

#[test]
fn intraday_never_sees_same_day_flow_before_1540_kst() {
    let candles = vec![
        Candle::new(kst_ts("20260612", "1000"), 1.0, 1.0, 1.0, 1.0, 1.0),
        Candle::new(kst_ts("20260612", "1545"), 1.0, 1.0, 1.0, 1.0, 1.0),
    ];
    let value = series("foreign_net_buy", "value", 1.0, &candles, "5m", Some(rows()));
    let days = series("foreign_net_buy", "consecutive_days", 1.0, &candles, "5m", Some(rows()));
    assert_eq!((value[0], days[0]), (70.0, 3.0));
    assert_eq!((value[1], days[1]), (80.0, 4.0));
}

#[test]
fn missing_rows_or_invalid_period_stay_nan_not_zero() {
    let candles = daily_candles();
    assert!(series("foreign_net_buy", "value", 1.0, &candles, "1d", None).iter().all(|v| v.is_nan()));
    assert!(series("foreign_net_buy", "value", 1.0, &candles, "1d", Some(vec![])).iter().all(|v| v.is_nan()));
    assert!(series("foreign_net_buy", "value", 0.0, &candles, "1d", Some(rows())).iter().all(|v| v.is_nan()));
    assert!(series("foreign_net_buy", "value", 1.5, &candles, "1d", Some(rows())).iter().all(|v| v.is_nan()));
}

#[test]
fn authoring_validation_rejects_bad_period_and_typo_keys() {
    use crate::c1_preparation::requirements::validate_u36_builder;
    let params = |v: serde_json::Value| -> BTreeMap<String, Value> { serde_json::from_value(v).unwrap() };
    for id in ["foreign_net_buy", "inst_net_buy", "retail_net_buy"] {
        for output in ["value", "qty", "consecutive_days"] {
            assert!(validate_u36_builder(id, output, &params(json!({"period": 3})), "x").is_ok(), "{id}/{output}");
            assert!(validate_u36_builder(id, output, &params(json!({})), "x").is_ok());
            for bad in [json!(0), json!(1.5), json!(-2)] {
                let error = validate_u36_builder(id, output, &params(json!({"period": bad})), "x").unwrap_err();
                assert!(error.starts_with("INDICATOR_PARAMETER_INVALID"), "{id}/{output}: {error}");
            }
            let typo = validate_u36_builder(id, output, &params(json!({"perod": 3})), "x").unwrap_err();
            assert!(typo.starts_with("UNKNOWN_EXECUTION_KEY"), "{typo}");
        }
        assert!(crate::indicator_map::resolve_indicator(id, "bogus", &BTreeMap::new()).is_none());
    }
}

#[test]
fn omitted_or_null_period_defaults_to_one_but_explicit_invalid_period_stays_nan() {
    let candles = daily_candles();
    let context = RuntimeSeriesContext {
        base_timeframe: "1d".into(),
        market: Some(crate::indicator_context::EvalMarket::new(false)),
        investor_flow: Some(rows()),
        ..Default::default()
    };
    let plan_with_params = |params: Option<Value>| {
        let mut data = Map::from_iter([
            ("indicator_id".into(), json!("foreign_net_buy")),
            ("alias".into(), json!("flow")),
            ("output".into(), json!("value")),
        ]);
        if let Some(params) = params {
            data.insert("params".into(), params);
        }
        let node = RuntimeGraphNode {
            id: "flow".into(),
            kind: "indicator".into(),
            title: "flow".into(),
            data,
        };
        crate::graph_runtime::model::build_plan(
            "bar_close".into(), BTreeMap::new(), BTreeMap::new(), Default::default(), vec![node], Vec::new(),
        ).unwrap()
    };
    for params in [None, Some(json!({})), Some(json!({"period": null}))] {
        let plan = plan_with_params(params.clone());
        let values = build_indicator_cache(&plan, &candles, Some(&context))["flow"].clone();
        assert_eq!(values[9], 80.0, "period default: {params:?}");
        assert_eq!(values[0], 10.0, "period default: {params:?}");
    }
    for bad in [json!({"period": 0}), json!({"period": -1}), json!({"period": 1.5}), json!({"period": "bad"})] {
        let plan = plan_with_params(Some(bad.clone()));
        let values = build_indicator_cache(&plan, &candles, Some(&context))["flow"].clone();
        assert!(values.iter().all(|value| value.is_nan()), "explicit invalid period must stay NaN: {bad}");
    }
}
