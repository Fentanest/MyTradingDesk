//! WTS #134 Phase B: pre-activation confirmed bars are warmup, orders need a bar
//! settled at or after the activation, and minute reproducibility is refused at
//! save/start time only.
use super::*;
use crate::c1_preparation::{
    lifecycle::Context,
    observation::{source_key, Anchor, Anchors, SourceIdentity},
    requirements::Unavailable,
};
use crate::candle::Candle;
use chrono::TimeZone;

fn identity() -> SourceIdentity {
    SourceIdentity {
        market: "kospi".into(),
        listing_exchange: "KOSPI".into(),
        symbol: "005930".into(),
        venue: "J".into(),
        tr: "S3_".into(),
        source_period: "1m".into(),
        label: "interval_start.v1".into(),
        price: "trade".into(),
    }
}

fn job(activated_at_ms: i64, effective_start_ms: i64) -> WatchBotPersistedJob {
    let id = identity();
    let key = source_key(&id);
    let mut job: WatchBotPersistedJob = serde_json::from_value(serde_json::json!({
        "config": {"id":"w134", "name":"w134", "strategy_name":"fixture", "dry_run":true, "market_session":"J"},
        "runtime": {}
    }))
    .unwrap();
    job.runtime.observation_context = Some(Context {
        schema_version: 1,
        epoch_id: "e".into(),
        activated_at_ms,
        reason: "explicit_start".into(),
        policy_revision: "p".into(),
        requirements_revision: "r".into(),
    });
    job.runtime.observation_anchors = Some(Anchors(std::collections::BTreeMap::from([(
        key.clone(),
        Anchor { first_valid_received_at_ms: 0, effective_start_ms, source_generation: "g".into() },
    )])));
    job.runtime.observation_sources = Some(std::collections::BTreeMap::from([(key, id)]));
    job
}

fn rows(n: i64) -> Vec<Candle> {
    (0..n).map(|i| Candle::new(60 * (i + 1), 10.0, 11.0, 9.0, 10.0, 1.0)).collect()
}

#[test]
fn confirmed_bars_before_the_activation_are_returned_as_warmup() {
    let rows = rows(30);
    // anchor starts after every row; the old cut would have left nothing
    let job = job(5_000_000, 4_000_000);
    let visible = observation_inputs::observed_rows(&job, "005930", &rows, None).unwrap();
    assert_eq!(visible.len(), 30);
    // every other unavailable class still blocks
    let mut bad = rows.clone();
    bad[10].ts = bad[9].ts;
    assert_eq!(observation_inputs::observed_rows(&job, "005930", &bad, None), Err(Unavailable::InvalidInput));
    let mut nan = rows.clone();
    nan[3].close = f64::NAN;
    assert_eq!(observation_inputs::observed_rows(&job, "005930", &nan, None), Err(Unavailable::InvalidInput));
    let mut pending = job.clone();
    pending.runtime.observation_anchors = None;
    assert_eq!(
        observation_inputs::observed_rows(&pending, "005930", &rows, None),
        Err(Unavailable::ObservationStartPending)
    );
}

#[test]
fn order_gate_is_the_later_of_activation_and_anchor_and_fails_closed() {
    assert_eq!(observation_inputs::order_gate_ms(&job(5_000, 9_000), "005930", None), Ok(9_000));
    assert_eq!(observation_inputs::order_gate_ms(&job(9_000, 5_000), "005930", None), Ok(9_000));
    let mut no_context = job(1, 1);
    no_context.runtime.observation_context = None;
    assert_eq!(
        observation_inputs::order_gate_ms(&no_context, "005930", None),
        Err(Unavailable::ObservationStartPending)
    );
    let mut pending = job(5_000, 9_000);
    pending.runtime.observation_anchors = None;
    assert_eq!(observation_inputs::order_gate_ms(&pending, "005930", None), Ok(5_000));
    assert!(observation_inputs::settled_since_activation(9_000, 9_000));
    assert!(!observation_inputs::settled_since_activation(8_999, 9_000));
}

/// A KR daily bar's canonical settlement decides the gate: activating after the
/// close of day D (but the same day) blocks D's bar and the next trading day passes.
#[test]
fn kr_daily_bar_settled_before_a_late_activation_cannot_order_but_the_next_day_can() {
    let key = super::history::coordinate("/unused", "005930", "self", "1d", "J").unwrap();
    let day = |d: u32| chrono::Utc.with_ymd_and_hms(2026, 12, d, 0, 0, 0).unwrap().timestamp();
    let settled = |ts| {
        crate::history_cache::bar_timing_for_us_daily_signal(
            &key, ts, crate::history_cache::UsDailySignalTiming::AfterSettlement,
        )
        .unwrap()
        .1
            * 1000
    };
    let (d10, d11) = (settled(day(10)), settled(day(11)));
    assert!(d11 > d10);
    // activated 30 minutes after the 10th's settlement
    let gate = observation_inputs::order_gate_ms(&job(d10 + 30 * 60_000, 0), "005930", None).unwrap();
    assert!(!observation_inputs::settled_since_activation(d10, gate), "retroactive buy on the settled bar");
    assert!(observation_inputs::settled_since_activation(d11, gate), "next trading day must trade");
    // activated exactly at the settlement still trades that bar
    let exact = observation_inputs::order_gate_ms(&job(d10, 0), "005930", None).unwrap();
    assert!(observation_inputs::settled_since_activation(d10, exact));
}

fn minute_plan(indicator_id: &str, params: serde_json::Value) -> crate::graph_runtime::model::RuntimeGraphPlan {
    let node = crate::graph_runtime::model::RuntimeGraphNode {
        id: "i".into(),
        kind: "indicator".into(),
        title: "i".into(),
        data: serde_json::json!({"alias":"a","indicator_id":indicator_id,"params":params,
            "series_target":"self","series_timeframe":"5m"})
            .as_object().unwrap().clone(),
    };
    crate::graph_runtime::model::build_plan(
        "bar_close".into(), Default::default(), Default::default(), Default::default(),
        vec![node], Vec::new(),
    ).unwrap()
}

#[test]
fn minute_warmup_comes_from_the_shared_rule_table_and_refuses_unreproducible_settings() {
    use crate::c1_preparation::requirements::MinuteLine;
    let line = MinuteLine::Us;
    let obv = super::history::graph_minimum_line(&minute_plan("obv", serde_json::json!({})), "5m", "self", "5m", line).unwrap();
    // one full US trading-day line at 5m (960 / 5 = 192 bars) at least
    assert!(obv >= 192, "{obv}");
    let div = super::history::graph_minimum_line(
        &minute_plan("rsi_divergence_bull", serde_json::json!({"period":14,"pivot_span":3,"lookback_bars":20})),
        "5m", "self", "5m", line,
    ).unwrap();
    assert!(div >= 225, "{div}");
    // a higher_tf group longer than the shortest trading day is refused with a reason
    let err = super::history::graph_minimum_line(
        &minute_plan("higher_tf_ema", serde_json::json!({"group_bars":400,"period":20})),
        "5m", "self", "5m", MinuteLine::KrKrx,
    ).unwrap_err();
    assert!(err.contains("완성되지"), "{err}");
}

/// Restart (`bootstrap`) must not switch a running job off because of the new
/// minute-reproducibility refusal: only create/update/start call it, and the
/// evaluation cycle blocks entries through `runtime_minimum` instead.
#[test]
fn minute_reproducibility_refusal_is_wired_to_save_and_start_but_not_to_restart() {
    let source = include_str!("manager_api.rs");
    let call = "validate_minute_reproducibility_activation";
    assert_eq!(source.matches(call).count(), 3, "upsert, execution-selection start and start_job only");
    let restart = source.find("validate_dry_run_live_only_activation").unwrap();
    assert!(source[..restart].find(call).is_none(), "restart path must not call it");
}
