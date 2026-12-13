//! WTS #134 Phase B: the watch bot's market context (KST day / ET trading date) reaches
//! minute `obv`, a daily auxiliary `obv@1d` keeps the daily definition, and auxiliary
//! series are blocked unless received and finite where they are read.
use super::*;
use crate::graph_runtime::model::{build_plan, RuntimeGraphNode};
use crate::indicator_context::EvalMarket;
use chrono::TimeZone;
use serde_json::{json, Map};

fn indicator(id: &str, alias: &str, params: Value, target: &str, timeframe: &str) -> RuntimeGraphNode {
    RuntimeGraphNode {
        id: alias.into(),
        kind: "indicator".into(),
        title: alias.into(),
        data: Map::from_iter([
            ("indicator_id".into(), json!(id)),
            ("alias".into(), json!(alias)),
            ("output".into(), json!("value")),
            ("params".into(), params),
            ("series_target".into(), json!(target)),
            ("series_timeframe".into(), json!(timeframe)),
        ]),
    }
}

fn plan(nodes: Vec<RuntimeGraphNode>) -> RuntimeGraphPlan {
    build_plan("bar_close".into(), BTreeMap::new(), BTreeMap::new(), Default::default(), nodes, Vec::new())
        .unwrap()
}

fn rising(ts: &[i64]) -> Vec<Candle> {
    ts.iter()
        .enumerate()
        .map(|(i, ts)| {
            let c = 100.0 + i as f64;
            Candle::new(*ts, c, c + 1.0, c - 1.0, c, 10.0)
        })
        .collect()
}

fn context(base: &str, market: bool, us: bool) -> RuntimeSeriesContext {
    RuntimeSeriesContext {
        base_timeframe: base.into(),
        market: market.then(|| EvalMarket::new(us)),
        ..Default::default()
    }
}

#[test]
fn minute_obv_resets_on_the_kst_trading_day_and_daily_aux_keeps_the_daily_definition() {
    let seoul = chrono_tz::Asia::Seoul;
    let at = |d: u32, h: u32, m: u32| seoul.with_ymd_and_hms(2026, 12, d, h, m, 0).unwrap().timestamp();
    let minutes = rising(&[at(10, 15, 28), at(10, 15, 29), at(11, 9, 0), at(11, 9, 1)]);
    let daily = rising(&[at(8, 0, 0), at(9, 0, 0), at(10, 0, 0), at(11, 0, 0)]);
    let plan = plan(vec![
        indicator("obv", "obv_m", json!({}), "self", "1m"),
        indicator("obv", "obv_d", json!({}), "self", "1d"),
    ]);
    let mut ctx = context("1m", true, false);
    ctx.series.insert(RuntimeSeriesRef::new("self", "1d"), daily);
    let cache = build_indicator_cache(&plan, &minutes, Some(&ctx));
    // new trading day (KST) -> first bar is 0 again, then accumulates inside the day only
    assert_eq!(cache["obv_m"][0], 0.0);
    assert_eq!(cache["obv_m"][1], 10.0);
    assert_eq!(cache["obv_m"][2], 0.0);
    assert_eq!(cache["obv_m"][3], 10.0);
    // `obv@1d` is the cumulative daily OBV (no per-day reset) aligned to the minute axis
    assert_eq!(cache["obv_d"][3], 30.0);
    // without a market the minute definition cannot be chosen: the daily one is kept
    let plain = build_indicator_cache(&plan, &minutes, Some(&context("1m", false, false)));
    assert_eq!(plain["obv_m"][3], 30.0);
}

#[test]
fn minute_obv_resets_at_the_20_00_et_trading_date_roll() {
    let ny = chrono_tz::America::New_York;
    let at = |d: u32, h: u32, m: u32| ny.with_ymd_and_hms(2026, 12, d, h, m, 0).unwrap().timestamp();
    // 19:58/19:59 ET belong to the 10th, 20:00 ET already to the next trading date.
    let minutes = rising(&[at(10, 19, 58), at(10, 19, 59), at(10, 20, 0), at(10, 20, 1)]);
    let plan = plan(vec![indicator("obv", "obv_m", json!({}), "self", "1m")]);
    let cache = build_indicator_cache(&plan, &minutes, Some(&context("1m", true, true)));
    assert_eq!(cache["obv_m"][..4], [0.0, 10.0, 0.0, 10.0]);
    // the same bars as a KST line split at the KST date instead (market really matters)
    let kr = build_indicator_cache(&plan, &minutes, Some(&context("1m", true, false)));
    assert_ne!(kr["obv_m"].to_vec(), cache["obv_m"].to_vec());
}

fn condition_plan(aux_target: &str, aux_timeframe: &str, params: Value) -> RuntimeGraphPlan {
    let mut plan = plan(vec![indicator("ema", "aux", params, aux_target, aux_timeframe)]);
    let condition = RuntimeGraphNode {
        id: "cond".into(),
        kind: "condition".into(),
        title: "cond".into(),
        data: Map::from_iter([
            ("left_indicator_alias".into(), json!("aux")),
            ("operator".into(), json!(">")),
            ("right_value".into(), json!(0)),
        ]),
    };
    plan.nodes.insert("cond".into(), condition);
    let edge = crate::graph_runtime::model::RuntimeGraphEdge {
        source: "aux".into(),
        target: "cond".into(),
        branch: None,
    };
    plan.incoming.entry("cond".into()).or_default().push(edge.clone());
    plan.outgoing.entry("aux".into()).or_default().push(edge);
    plan
}

#[test]
fn auxiliary_series_is_blocked_unless_loaded_and_finite_at_the_cursor() {
    let base = rising(&(0..30).map(|i| 1_000 + i * 60).collect::<Vec<_>>());
    let plan = condition_plan("self", "1d", json!({"period": 5}));
    let key = RuntimeSeriesRef::new("self", "1d");
    let kind = |p: &RuntimeGraphPlan| p.nodes["aux"].kind.clone();
    // no context at all: the original blanket refusal
    assert_eq!(kind(&guard_observation_dependencies(&plan, "1m", Some(&base), None)), "trigger");
    // context without the series: not received -> blocked
    let empty = context("1m", true, false);
    let guarded = guard_observation_dependencies(&plan, "1m", Some(&base), Some(&empty));
    assert_eq!(kind(&guarded), "trigger");
    assert_eq!(guarded.nodes["cond"].kind, "trigger");
    // too few auxiliary bars (EMA5 needs 5): NaN at the cursor -> blocked, never `false`
    let mut short = context("1m", true, false);
    short.series.insert(key.clone(), rising(&[10, 20, 30]));
    assert_eq!(kind(&guard_observation_dependencies(&plan, "1m", Some(&base), Some(&short))), "trigger");
    // enough auxiliary bars: allowed
    let mut ready = context("1m", true, false);
    ready.series.insert(key, rising(&[10, 20, 30, 40, 50, 60, 70, 80]));
    let guarded = guard_observation_dependencies(&plan, "1m", Some(&base), Some(&ready));
    assert_eq!(kind(&guarded), "indicator");
    assert_eq!(guarded.nodes["cond"].kind, "condition");
}

/// The guard checks the offsets the condition really reads: with a forming bar the
/// closed read sits one bar back, where the auxiliary value may not exist yet.
#[test]
fn auxiliary_value_is_checked_at_the_closed_offset_the_condition_reads() {
    let base = rising(&(0..30).map(|i| 1_000 + i * 60).collect::<Vec<_>>());
    let mut ctx = context("1m", true, false);
    // the 5th auxiliary bar (first finite EMA5) lands exactly on the last base bar
    ctx.series.insert(RuntimeSeriesRef::new("self", "1d"), rising(&[2_500, 2_560, 2_620, 2_680, 2_740]));
    let mut at_cursor = condition_plan("self", "1d", json!({"period": 5}));
    let guarded = guard_observation_dependencies(&at_cursor, "1m", Some(&base), Some(&ctx));
    assert_eq!(guarded.nodes["aux"].kind, "indicator", "read at the last bar is finite");
    at_cursor.nodes.get_mut("cond").unwrap().data.extend([
        ("candle_reference".to_string(), json!("closed_offset")),
        ("candle_offset_bars".to_string(), json!(1)),
    ]);
    let guarded = guard_observation_dependencies(&at_cursor, "1m", Some(&base), Some(&ctx));
    assert_eq!(guarded.nodes["aux"].kind, "trigger", "the closed read one bar back is NaN");
    assert_eq!(guarded.nodes["cond"].kind, "trigger");
}
