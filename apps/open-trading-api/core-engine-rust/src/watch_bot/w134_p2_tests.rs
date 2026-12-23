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

/// Before the activation (the bar settled earlier than the gate): a held position's
/// protective risk exit passes, while a plain strategy Sell and a Buy are held.
#[test]
fn pre_activation_bar_holds_buy_and_plain_sell_but_not_a_held_protective_exit() {
    use crate::strategy::Action;
    let old_bar = || Ok(1_000);
    let gate = || Ok(2_000);
    for action in [Action::Buy, Action::Sell] {
        assert!(observation_inputs::activation_gate(&action, false, gate(), old_bar).is_err());
    }
    // trailing_stop / stop_loss ... exits of a held position (flag from the graph signal)
    assert!(observation_inputs::activation_gate(&Action::Sell, true, gate(), old_bar).is_ok());
    // a missing gate fails closed for ordinary orders but never traps a protective exit
    assert!(observation_inputs::activation_gate(&Action::Sell, true, Err("x".into()), old_bar).is_ok());
    assert!(observation_inputs::activation_gate(&Action::Buy, false, Err("x".into()), old_bar).is_err());
    // a bar settled at or after the gate trades normally; Hold is never gated
    assert!(observation_inputs::activation_gate(&Action::Buy, false, gate(), || Ok(2_000)).is_ok());
    assert!(observation_inputs::activation_gate(&Action::Hold, false, gate(), old_bar).is_ok());
}

fn minute_graph_job(indicator: &str, params: serde_json::Value) -> WatchBotPersistedJob {
    serde_json::from_value(serde_json::json!({
        "config": {
            "id": "w134-minute", "name": "w134", "strategy_name": "w134", "strategy_kind": "graph",
            "enabled": true, "dry_run": true, "execution_provider": "kiwoom", "execution_profile": "prod",
            "market_session": "J", "signal_timeframe": "5m", "allow_overnight": true,
            "stocks": [{"code": "005930", "exchange_name": "KOSPI"}],
            "builder_state": {"algorithm": {"graph": {
                "entryTrigger": "bar_close",
                "nodes": [
                    {"id": "trigger", "kind": "trigger", "data": {"trigger": "bar_close"}},
                    {"id": "ind", "kind": "indicator", "data": {"indicator_id": indicator, "alias": "a",
                        "output": "value", "params": params}},
                    {"id": "buy", "kind": "action", "data": {"action": "buy"}}
                ],
                "edges": [{"source": "trigger", "target": "ind"}, {"source": "ind", "target": "buy"}]
            }}}
        },
        "runtime": {"status": "running"}
    }))
    .unwrap()
}

/// A job that was already running keeps running across a restart even though the
/// save/start-time refusal now rejects its minute indicator: only new entries stop
/// (`runtime_minimum`), so the holdings' protection loop is never switched off.
#[tokio::test]
async fn bootstrap_keeps_a_running_job_with_an_unreproducible_minute_indicator_enabled() {
    let test_temp = crate::test_temp::TestTempDir::new("w134-bootstrap");
    let root = test_temp.path().to_path_buf();
    let root_text = root.to_str().unwrap();
    let state = std::sync::Arc::new(crate::series_fetch::tests::n7f_test_state(&root, "http://127.0.0.1:0"));
    let kind = WATCH_BOT_WORKSPACE_KIND_DRY_RUN;
    let mut job = minute_graph_job("kama", serde_json::json!({"period": 10}));
    // the same job is refused by the save/start-time check ...
    let refusal = decision::validate_minute_reproducibility_activation(&state, &job.config).unwrap_err();
    assert!(refusal.contains("수렴 범위 미확인"), "{refusal}");
    // ... and the daily variant of it is not
    let mut daily = job.config.clone();
    daily.signal_timeframe = "1d".into();
    assert!(decision::validate_minute_reproducibility_activation(&state, &daily).is_ok());
    // ... yet restart leaves it enabled
    observation_inputs::fixture_activated(&mut job);
    let mut workspace = empty_workspace("fixture", "prod", kind);
    workspace.kill_switch = false;
    workspace.jobs.push(job);
    persistence::save_workspace_file_with_head(root_text, &mut workspace).unwrap();
    state.watch_bot.bootstrap(state.clone()).await;
    let snapshot = state.watch_bot.workspace_snapshot("fixture", "prod", kind).await;
    let job = &snapshot.jobs[0];
    assert!(job.config.enabled, "restart switched the running job off: {:?}", job.runtime.last_error);
    assert_ne!(job.runtime.status, "error", "{:?}", job.runtime.last_error);
}

/// Save/start-time refusal and the run-time minimum come from one rule table, so
/// they agree on every minute indicator (and never refuse a daily or confirmed one).
#[test]
fn save_time_refusal_and_runtime_minimum_agree() {
    use crate::c1_preparation::{preparation::validate_minute_reproducibility, requirements::MinuteLine};
    for (id, params, refused) in [
        ("kama", serde_json::json!({"period":10}), true),
        ("sar", serde_json::json!({"step":0.02,"max_step":0.2}), true),
        ("adx_plus_di", serde_json::json!({"period":14}), false),
        ("ema", serde_json::json!({"period":20}), false),
        ("obv", serde_json::json!({}), false),
    ] {
        let plan = minute_plan(id, params);
        let save = validate_minute_reproducibility("5m", "kr", Some("J"), [None, None], Some(&plan));
        let run = super::history::graph_minimum_line(&plan, "5m", "self", "5m", MinuteLine::KrKrx);
        assert_eq!(save.is_err(), refused, "{id}: {save:?}");
        assert_eq!(run.is_err(), refused, "{id}: {run:?}");
    }
    // the daily series of the same indicator is never refused
    let mut daily = minute_plan("kama", serde_json::json!({"period":10}));
    daily.nodes.get_mut("i").unwrap().data.insert("series_timeframe".into(), serde_json::json!("1d"));
    assert!(validate_minute_reproducibility("1d", "kr", Some("J"), [None, None], Some(&daily)).is_ok());
}

/// The save/start check and the cycle agree at the `MAX_BARS` edge: `ema(240)` is below the
/// ceiling in the rule table alone but the cycle asks for the indicator's own warmup on top.
#[tokio::test]
async fn max_bars_edge_is_refused_identically_at_save_start_and_in_the_cycle() {
    let test_temp = crate::test_temp::TestTempDir::new("w134-max-bars");
    let root = test_temp.path().to_path_buf();
    let state = std::sync::Arc::new(crate::series_fetch::tests::n7f_test_state(&root, "http://127.0.0.1:0"));
    for (period, refused) in [(200, false), (240, true)] {
        let job = minute_graph_job("ema", serde_json::json!({"period": period}));
        let table = crate::c1_preparation::requirements::minute_reproducibility_bars(
            "ema", &[period as f64], crate::c1_preparation::requirements::MinuteLine::KrKrx, 5,
        );
        if refused {
            assert!(table.is_ok(), "the rule table alone passes ema({period})");
        }
        let save = decision::validate_minute_reproducibility_activation(&state, &job.config);
        let runtime = decision::resolve_job_runtime(&state, &job.config).unwrap();
        let minimum = super::history::runtime_minimum(&runtime, &job.config).unwrap();
        let cycle = super::history::fetch(
            &state, "005930", "self", "5m", "J", chrono::Utc::now(), minimum, None,
        )
        .await;
        let cycle_refused = cycle.as_ref().is_err_and(|e| e.contains("과거 봉 한도로 준비 불가"));
        assert_eq!(save.is_err(), refused, "ema({period}) save/start: {save:?} (cycle needs {minimum})");
        assert_eq!(cycle_refused, refused, "ema({period}) cycle: {cycle:?} (needs {minimum})");
        if refused {
            assert!(save.unwrap_err().contains("상한"));
        }
    }
}

fn minute_plan_output(
    indicator_id: &str,
    output: &str,
    params: serde_json::Value,
) -> crate::graph_runtime::model::RuntimeGraphPlan {
    let node = crate::graph_runtime::model::RuntimeGraphNode {
        id: "i".into(),
        kind: "indicator".into(),
        title: "i".into(),
        data: serde_json::json!({
            "alias": "a",
            "indicator_id": indicator_id,
            "output": output,
            "params": params,
            "series_target": "self",
            "series_timeframe": "5m"
        })
        .as_object()
        .unwrap()
        .clone(),
    };
    crate::graph_runtime::model::build_plan(
        "bar_close".into(),
        Default::default(),
        Default::default(),
        Default::default(),
        vec![node],
        Vec::new(),
    )
    .unwrap()
}

#[test]
fn minute_requirement_covers_price_source_beta_alpha_change_outputs() {
    use crate::c1_preparation::requirements::MinuteLine;
    let cases = [
        ("price_source", "open"),
        ("price_source", "high"),
        ("price_source", "low"),
        ("price_source", "close"),
        ("price_source", "volume"),
        ("price_source", "change"),
        ("beta", "value"),
        ("alpha", "value"),
        ("change", "value"),
    ];
    for (id, output) in cases {
        let plan = minute_plan_output(id, output, serde_json::json!({}));
        let result = super::history::graph_minimum_line(
            &plan,
            "5m",
            "self",
            "5m",
            MinuteLine::KrKrx,
        );
        assert!(result.is_ok(), "{id}.{output}: {result:?}");
        assert!(!format!("{result:?}").contains("UnsupportedRequirement"), "{id}.{output}");
    }
}

const CATALOG: &[(&str, &[&str])] = &[
    ("sma", &["value"]),
    ("ema", &["value"]),
    ("dema", &["value"]),
    ("tema", &["value"]),
    ("hma", &["value"]),
    ("kama", &["value"]),
    ("alma", &["value"]),
    ("lwma", &["value"]),
    ("trima", &["value"]),
    ("t3", &["value"]),
    ("zlema", &["value"]),
    ("wma", &["value"]),
    ("frama", &["value"]),
    ("vidya", &["value"]),
    ("price_source", &["close", "open", "high", "low", "volume", "change"]),
    ("rsi", &["value"]),
    ("stochastic", &["k", "d"]),
    ("stochrsi", &["k", "d"]),
    ("macd", &["value", "signal", "histogram"]),
    ("cci", &["value"]),
    ("williams_r", &["value"]),
    ("momentum", &["value"]),
    ("roc", &["value"]),
    ("apo", &["value"]),
    ("ppo", &["value", "signal", "histogram"]),
    ("aroon", &["value", "aroon_up", "aroon_down"]),
    ("cmo", &["value"]),
    ("ao", &["value"]),
    ("cho", &["value"]),
    ("ultosc", &["value"]),
    ("trix", &["value"]),
    ("tsi", &["value", "signal"]),
    ("rvi", &["value"]),
    ("dpo", &["value"]),
    ("kvo", &["value", "signal"]),
    ("adx", &["value", "plus_di", "minus_di"]),
    ("adxr", &["value"]),
    ("ichimoku", &["tenkan", "kijun", "senkou_a", "senkou_b", "chikou"]),
    ("sar", &["value"]),
    ("vortex", &["plus_vi", "minus_vi"]),
    ("chop", &["value"]),
    ("kst", &["value", "signal"]),
    ("coppock", &["value"]),
    ("supertrend", &["value", "direction"]),
    ("mass_index", &["value"]),
    ("schaff", &["value"]),
    ("fisher", &["value"]),
    ("obv", &["value"]),
    ("ad", &["value"]),
    ("adl", &["value"]),
    ("cmf", &["value"]),
    ("mfi", &["value"]),
    ("force", &["value"]),
    ("vwap", &["value"]),
    ("session_vwap", &["value"]),
    ("volume_sma", &["value"]),
    ("volume_ema", &["value"]),
    ("turnover", &["value"]),
    ("foreign_net_buy", &["value", "qty", "consecutive_days"]),
    ("inst_net_buy", &["value", "qty", "consecutive_days"]),
    ("retail_net_buy", &["value", "qty", "consecutive_days"]),
    ("volume_ratio", &["value"]),
    ("volume_spike", &["value"]),
    ("ema_distance_pct", &["value"]),
    ("ma_gap_pct", &["gap_pct", "change_pct"]),
    ("range_compression", &["value"]),
    ("lower_high_count", &["value"]),
    ("higher_low_count", &["value"]),
    ("rsi_regime", &["bull", "bear"]),
    ("macd_divergence", &["bull", "bear"]),
    ("rsi_divergence", &["bull", "bear"]),
    ("stochastic_divergence", &["bull", "bear"]),
    ("adaptive_exit", &["trail_level", "inhibit_exit", "allow_exit", "overheat_exit", "bull_mode", "trail_pct"]),
    ("supercycle_regime", &["active", "score"]),
    ("higher_tf_ema", &["value"]),
    ("higher_tf_rsi_regime", &["bull", "bear"]),
    ("vwma", &["value"]),
    ("eom", &["value"]),
    ("atr", &["value"]),
    ("atr_trailing_stop", &["value"]),
    ("natr", &["value"]),
    ("bollinger", &["upper", "middle", "lower", "percent_b", "bandwidth"]),
    ("keltner", &["upper", "middle", "lower"]),
    ("donchian", &["upper", "lower"]),
    ("std", &["value"]),
    ("variance", &["value"]),
    ("accbands", &["upper", "middle", "lower"]),
    ("beta", &["value"]),
    ("alpha", &["value"]),
    ("maximum", &["value"]),
    ("minimum", &["value"]),
    ("highest_high", &["value"]),
    ("lowest_low", &["value"]),
    ("high_pullback_level", &["value"]),
    ("low_rebound_level", &["value"]),
    ("high_breakout_level", &["value"]),
    ("recent_extrema_band", &["high_ref", "low_ref", "high_trigger", "low_trigger"]),
    ("opening_range", &["high", "low", "mid", "range_pct"]),
    ("time_window_guard", &["allow_entry", "force_exit", "overnight_allowed"]),
    ("midpoint", &["value"]),
    ("midprice", &["value"]),
    ("logr", &["value"]),
    ("ibs", &["value"]),
    ("bop", &["value"]),
    ("regression", &["value", "slope", "intercept"]),
    ("pivot", &["high", "low"]),
    ("augen", &["value"]),
    ("consecutive", &["value"]),
    ("disparity", &["value"]),
    ("volatility_ind", &["value"]),
    ("change", &["value"]),
    ("returns", &["value"]),
];
const CANDLESTICK_IDS: &[&str] = &[
    "doji", "dragonfly_doji", "gravestone_doji", "long_legged_doji", "hammer", "hanging_man", "inverted_hammer", "shooting_star",
    "marubozu", "closing_marubozu", "spinning_top", "belt_hold", "high_wave", "rickshaw_man", "engulfing", "harami",
    "harami_cross", "piercing", "dark_cloud_cover", "counterattack", "on_neck", "in_neck", "thrusting", "separating_lines",
    "kicking", "matching_low", "gap_side_by_side_white", "homing_pigeon", "dojistar", "morning_star", "morning_doji_star", "evening_star",
    "evening_doji_star", "three_white_soldiers", "three_black_crows", "three_inside", "three_outside", "abandoned_baby", "three_stars_in_south", "advance_block",
    "stalled_pattern", "tasuki_gap", "upside_gap_two_crows", "three_line_strike", "unique_three_river", "breakaway", "mat_hold", "rising_three_methods",
    "falling_three_methods", "ladder_bottom", "concealing_baby_swallow", "stick_sandwich", "tristar", "identical_three_crows", "two_crows", "up_down_gap_three_methods",
    "kicking_by_length", "deliberation", "upside_tasuki_gap", "downside_tasuki_gap", "side_by_side_white_lines", "meeting_lines", "opening_marubozu", "matching_high",
    "tweezer_top", "tweezer_bottom",
];

#[test]
fn all_240_catalog_graph_minimum_lines_never_hit_unsupported_requirement() {
    use crate::c1_preparation::requirements::MinuteLine;
    let mut total = 0usize;
    let mut failures = Vec::new();
    let mut unconfirmed_outputs = 0usize;
    let mut unconfirmed_ids = std::collections::BTreeSet::new();
    let mut check = |id: &str, output: &str| {
        total += 1;
        let plan = minute_plan_output(id, output, serde_json::json!({}));
        match super::history::graph_minimum_line(&plan, "5m", "self", "5m", MinuteLine::KrKrx) {
            Ok(_) => {}
            Err(error) if error.contains("수렴 범위 미확인") => {
                unconfirmed_outputs += 1;
                unconfirmed_ids.insert(id.to_string());
            }
            Err(error) => failures.push(format!("{id}.{output}: {error}")),
        }
    };
    for (id, outputs) in CATALOG {
        for output in *outputs {
            check(id, output);
        }
    }
    for id in CANDLESTICK_IDS {
        check(id, "value");
    }
    assert_eq!(total, 240, "catalog coverage must stay 112+174 technical plus 66 candlestick outputs");
    assert!(failures.is_empty(), "unsupported/unexpected errors:\n{}", failures.join("\n"));
    assert_eq!(unconfirmed_ids.len(), 28, "{unconfirmed_ids:?}");
    assert_eq!(unconfirmed_outputs, 34);
}
