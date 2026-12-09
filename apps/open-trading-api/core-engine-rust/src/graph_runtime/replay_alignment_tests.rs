//! SW-P25-F2: settlement visibility across the preview's operand paths.
use super::*;
use crate::graph_runtime::model::{build_plan_from_strategy, RuntimeSeriesRef};
use chrono::{DateTime, Datelike, NaiveDate, Utc};
use std::collections::{BTreeMap, HashMap};

fn ts(s: &str) -> i64 {
    s.parse::<DateTime<Utc>>().unwrap().timestamp()
}
fn bar(at: i64, price: f64) -> Candle {
    Candle::new(at, price, price, price, price, 1000.)
}
fn day(s: &str) -> i64 {
    ts(&format!("{s}T00:00:00Z"))
}
fn fixture(tag: &str) -> crate::test_temp::TestTempDir {
    let test_temp = crate::test_temp::TestTempDir::new(&format!("sw-p25-f2-{tag}"));
    let root = test_temp.path().to_path_buf();
    let first = NaiveDate::from_ymd_opt(2026, 8, 1).unwrap();
    let entries = (0..73)
        .flat_map(|n| {
            let date = first + chrono::Duration::days(n);
            [("kr", "krx"), ("kr", "nxt"), ("us", "regular")]
                .into_iter()
                .map(move |(m, v)| {
                    if date.weekday().number_from_monday() > 5 {
                        crate::candle_expectations::tests::entry(
                            m,
                            v,
                            date,
                            crate::wts_calendar::types::CalendarState::ConfirmedClosed,
                        )
                    } else {
                        crate::candle_expectations::tests::ordinary(m, v, date)
                    }
                })
        })
        .collect();
    crate::wts_calendar::write_fixture(&root, entries);
    test_temp
}
fn plan(target: &str, timeframe: &str, direct: bool, offset: usize) -> RuntimeGraphPlan {
    let reference = if offset == 0 {
        "last_closed"
    } else {
        "closed_offset"
    };
    let yaml = format!("metadata:\n  name: SW-P25-F2\nstrategy:\n  id: sw_p25_f2\n  indicators:\n    - id: sma\n      alias: average\n      params: {{period: 1}}\n  entry:\n    conditions:\n      - indicator: average\n        operator: greater_than\n        value: 150\n        series_target: {target}\n        series_timeframe: {timeframe}\n        candle_reference: {reference}\n        candle_offset_bars: {offset}\n");
    let mut plan = build_plan_from_strategy(
        &crate::parser::parse_yaml_str(&yaml).unwrap(),
        &BTreeMap::new(),
    )
    .unwrap()
    .unwrap();
    if direct {
        let c = plan.nodes.get_mut("legacy_entry_condition_1").unwrap();
        for (key, value) in [
            ("left_type", "price"),
            ("left_price_field", "close"),
            ("left_series_target", target),
            ("left_series_timeframe", timeframe),
        ] {
            c.data.insert(key.into(), serde_json::json!(value));
        }
    }
    plan
}
fn run(
    root: &std::path::Path,
    session: &str,
    base: &str,
    at: i64,
    source: RuntimeSeriesRef,
    rows: Vec<Candle>,
    plan: &RuntimeGraphPlan,
) -> Result<usize, String> {
    let original = RuntimeSeriesContext {
        base_timeframe: base.into(),
        series: HashMap::from([(source, rows)]),
        ..Default::default()
    };
    let candles = vec![bar(at, 50.)];
    let (decisions, visible) = crate::watch_bot::history::preview_visibility(
        root.to_str().unwrap(),
        "005930",
        session,
        "2026-10-12T12:00:00Z".parse().unwrap(),
        plan,
        &candles,
        &original,
        Default::default(),
    )?;
    replay_execute_preview_with_visibility(
        plan,
        "005930",
        &candles,
        Some(&original),
        Some((&decisions, &visible)), None,
    )
    .map(|result| result.simulated_orders)
}

#[test]
fn swint2_auxiliary_index_year_uses_closed_years_only() {
    let test_temp = fixture("swint2-year");
    let root = test_temp.path().to_path_buf();
    let rows = vec![bar(day("2024-01-01"), 100.), bar(day("2025-01-01"), 200.), bar(day("2026-01-01"), 300.)];
    for (threshold, expected) in [(150., 1), (250., 0)] {
        let mut plan = plan("spx", "1y", false, 0);
        plan.nodes.get_mut("legacy_entry_condition_1").unwrap().data.insert("right_value".into(), serde_json::json!(threshold));
        assert_eq!(run(&root, "J", "15m", ts("2026-10-02T14:00:00+09:00"),
            RuntimeSeriesRef::new("spx", "1y"), rows.clone(), &plan).unwrap(), expected,
            "annual visibility threshold={threshold}");
    }
}

#[test]
fn kr_daily_base_sees_us_daily_only_after_both_closes_s1() {
    let test_temp = fixture("s1");
    let root = test_temp.path().to_path_buf();
    for direct in [false, true] {
        let plan = plan("spx", "1d", direct, 0);
        let rows = vec![bar(day("2026-10-01"), 100.), bar(day("2026-10-02"), 200.)];
        for (date, expected) in [("2026-10-02", 1), ("2026-10-05", 1)] {
            let orders = run(
                &root,
                "J",
                "1d",
                day(date),
                RuntimeSeriesRef::new("spx", "1d"),
                rows.clone(),
                &plan,
            )
            .unwrap();
            println!("S1 direct={direct} base={date} orders={orders}");
            assert_eq!(orders, expected);
        }
        let orders = run(
            &root.join("missing"),
            "J",
            "1d",
            day("2026-10-02"),
            RuntimeSeriesRef::new("spx", "1d"),
            rows,
            &plan,
        )
        .unwrap();
        // KR stock D becomes available at UTC21:00, after US ET16:00
        // (UTC20:00 on this date). Calendar absence does not change either clock.
        assert_eq!(orders, 1, "missing calendar keeps the same price visibility");
    }
}

#[test]
fn longer_auxiliary_minutes_wait_for_end_s2() {
    let test_temp = fixture("s2");
    let root = test_temp.path().to_path_buf();
    for direct in [false, true] {
        for offset in [0, 1] {
            let mut plan = plan("self", "60m", direct, offset);
            let rows = vec![
                bar(ts("2026-10-02T12:00:00+09:00"), 100.),
                bar(
                    ts("2026-10-02T13:00:00+09:00"),
                    if offset == 0 { 100. } else { 200. },
                ),
                bar(ts("2026-10-02T14:00:00+09:00"), 300.),
            ];
            for (at, expected) in [
                ("2026-10-02T14:15:00+09:00", 0),
                ("2026-10-02T14:45:00+09:00", 1),
            ] {
                let orders = run(
                    &root,
                    "J",
                    "15m",
                    ts(at),
                    RuntimeSeriesRef::new("self", "60m"),
                    rows.clone(),
                    &plan,
                )
                .unwrap();
                println!("S2 direct={direct} offset={offset} base={at} orders={orders}");
                assert_eq!(orders, expected);
            }
            if offset == 0 {
                plan.nodes
                    .get_mut("legacy_entry_condition_1")
                    .unwrap()
                    .data
                    .insert("candle_reference".into(), serde_json::json!("forming"));
                assert_eq!(
                    run(
                        &root,
                        "J",
                        "15m",
                        ts("2026-10-02T14:15:00+09:00"),
                        RuntimeSeriesRef::new("self", "60m"),
                        rows,
                        &plan
                    )
                    .unwrap(),
                    0
                );
            }
        }
    }
}

#[test]
fn period_and_divergence_visibility_table_s3_s4() {
    let test_temp = fixture("table");
    let root = test_temp.path().to_path_buf();
    // One table covers weekly/monthly completion and a pivot confirmed by a future bar.
    // Period values use the last calendar date +16h UTC, shared with history_cache.
    for (tf, target, previous, current, before, after) in [
        (
            "1w",
            "kospi",
            "2026-09-25",
            "2026-10-02",
            "2026-10-04T15:44:59Z",
            "2026-10-04T15:45:00Z",
        ),
        (
            "1mo",
            "kospi",
            "2026-08-31",
            "2026-09-30",
            "2026-09-30T15:44:59Z",
            "2026-09-30T15:45:00Z",
        ),
        (
            "15m",
            "self",
            "",
            "",
            "2026-10-02T10:29:00+09:00",
            "2026-10-02T10:44:00+09:00",
        ),
    ] {
        let divergence = tf == "15m";
        let mut plan = plan(target, tf, false, 0);
        let rows = if divergence {
            let prices = [100., 90., 80., 95., 85., 70., 90.];
            // Explicitly prove this input exposes full-range pivot backfill.
            assert_eq!(
                crate::indicators::rsi_divergence_bull(&prices, 2, 1, 6)[5],
                1.
            );
            assert_eq!(
                crate::indicators::rsi_divergence_bull(&prices[..6], 2, 1, 6)[5],
                0.
            );
            for node in plan.nodes.values_mut().filter(|n| n.kind == "indicator") {
                node.data.insert(
                    "indicator_id".into(),
                    serde_json::json!("rsi_divergence_bull"),
                );
                node.data.insert(
                    "params".into(),
                    serde_json::json!({"period":2,"pivot_span":1,"lookback_bars":6}),
                );
            }
            plan.nodes
                .get_mut("legacy_entry_condition_1")
                .unwrap()
                .data
                .insert("right_value".into(), serde_json::json!(0.5));
            prices
                .into_iter()
                .enumerate()
                .map(|(i, p)| bar(ts("2026-10-02T09:00:00+09:00") + i as i64 * 900, p))
                .collect()
        } else {
            vec![bar(day(previous), 100.), bar(day(current), 200.)]
        };
        for (at, expected) in [(before, 0), (after, 1)] {
            let orders = run(
                &root,
                if divergence { "J" } else { "NX" },
                if divergence { "1m" } else { "15m" },
                ts(at),
                RuntimeSeriesRef::new(target, tf),
                rows.clone(),
                &plan,
            )
            .unwrap();
            println!("S3/S4 tf={tf} base={at} orders={orders}");
            assert_eq!(orders, expected, "{tf} {at}");
        }
    }
}

#[test]
fn forming_daily_cannot_see_final_close_at_1000_b1() {
    let test_temp = fixture("b1");
    let root = test_temp.path().to_path_buf();
    for direct in [false, true] {
        let mut plan = plan("kospi", "1d", direct, 0);
        plan.nodes
            .get_mut("legacy_entry_condition_1")
            .unwrap()
            .data
            .insert("candle_reference".into(), serde_json::json!("forming"));
        let orders = run(
            &root,
            "J",
            "15m",
            ts("2026-10-02T10:00:00+09:00"),
            RuntimeSeriesRef::new("kospi", "1d"),
            vec![bar(day("2026-10-01"), 100.), bar(day("2026-10-02"), 200.)],
            &plan,
        )
        .unwrap();
        println!("B1 forming 10:00 direct={direct} orders={orders}");
        assert_eq!(
            orders, 0,
            "a historical forming reference cannot observe the final close"
        );
    }
}

#[test]
fn r17_u3_historical_forming_missing_vs_present_subbars() {
    use crate::watch_bot::history::{preview_forming_rows, preview_visibility};
    let test_temp = fixture("r17-forming");
    let root = test_temp.path().to_path_buf();
    let source = RuntimeSeriesRef::new("self", "1d");
    let mut graph = plan("self", "1d", true, 0);
    graph.nodes.get_mut("legacy_entry_condition_1").unwrap().data
        .insert("candle_reference".into(), serde_json::json!("forming"));
    let original = RuntimeSeriesContext { base_timeframe: "15m".into(), series: HashMap::from([
        (source.clone(), vec![bar(day("2026-10-01"), 90.), bar(day("2026-10-02"), 400.)]),
    ]), ..Default::default() };
    let base = [bar(ts("2026-10-02T10:00:00+09:00"), 50.), bar(ts("2026-10-02T10:15:00+09:00"), 50.)];
    let (decisions, visible) = preview_visibility(root.to_str().unwrap(), "005930", "J",
        "2026-10-02T12:00:00Z".parse().unwrap(), &graph, &base, &original, Default::default()).unwrap();
    let run = |subbars| {
        let samples = preview_forming_rows(root.to_str().unwrap(), "005930", "J", &graph,
            &base, &decisions, &original, &subbars, Default::default()).unwrap();
        let result = replay_execute_preview_with_visibility(&graph, "005930", &base, Some(&original),
            Some((&decisions, &visible)), Some(&samples)).unwrap();
        (samples, result)
    };
    let (samples, missing) = run(HashMap::new());
    assert_eq!(samples[&source], [None, None]);
    assert_eq!(missing.simulated_orders, 0);
    assert_eq!(missing.forming_warning.into_iter().count(), 1);
    let (samples, present) = run(HashMap::from([("self".into(), vec![
        Candle { volume: 0., ..bar(ts("2026-10-02T10:05:00+09:00"), 500.) },
        bar(ts("2026-10-02T10:10:00+09:00"), 160.),
        bar(ts("2026-10-02T10:20:00+09:00"), 170.),
        bar(ts("2026-10-02T15:00:00+09:00"), 350.),
    ])]));
    assert_eq!(samples[&source].iter().map(|row| row.unwrap().close).collect::<Vec<_>>(), [160.,170.]);
    assert_eq!(samples[&source][1].unwrap().open, 160.);
    assert_eq!(samples[&source][1].unwrap().high, 170.);
    assert_eq!(present.simulated_orders, 1);
    assert!(present.forming_warning.is_none());
    assert_eq!(original.series[&source][1].close, 400.);
}

#[test]
fn preview_keeps_original_evaluation_time_b2() {
    use crate::graph_runtime::interpreter::{
        evaluate_graph_plan_with_prepared_cache, evaluate_graph_plan_with_visibility,
    };
    use crate::graph_runtime::model::{build_plan, RuntimeGraphEdge, RuntimeGraphNode};
    use serde_json::Value;
    let node = |id: &str, kind: &str, data: Value| RuntimeGraphNode {
        id: id.into(),
        kind: kind.into(),
        title: id.into(),
        data: data.as_object().unwrap().clone(),
    };
    let plan = build_plan(
        "bar_close".into(),
        BTreeMap::new(),
        BTreeMap::new(),
        Default::default(),
        vec![
            node(
                "trigger",
                "trigger",
                serde_json::json!({"trigger":"bar_close"}),
            ),
            node(
                "risk",
                "risk",
                serde_json::json!({"rule":"time_window_guard","after":"09:00","before":"14:50"}),
            ),
            node("sell", "action", serde_json::json!({"action":"sell"})),
        ],
        vec![
            RuntimeGraphEdge {
                source: "trigger".into(),
                target: "risk".into(),
                branch: None,
            },
            RuntimeGraphEdge {
                source: "risk".into(),
                target: "sell".into(),
                branch: Some("true".into()),
            },
        ],
    )
    .unwrap();
    let row = WatchBotStockRuntime {
        graph_state: BTreeMap::from([("position_state".into(), Value::from("in_position"))]),
        ..Default::default()
    };
    let test_temp = fixture("b2");
    let root = test_temp.path().to_path_buf();
    let original = RuntimeSeriesContext {
        base_timeframe: "15m".into(),
        series: HashMap::from([(
            RuntimeSeriesRef::new("kospi", "1d"),
            vec![bar(day("2026-10-02"), 100.)],
        )]),
        ..Default::default()
    };
    let cache = HashMap::new();
    // Reviewer counterexample, then a normal control outside the window.
    for (at, expected) in [
        ("2026-10-02T14:45:00+09:00", Action::Hold),
        ("2026-10-02T15:00:00+09:00", Action::Sell),
    ] {
        let candles = vec![bar(ts(at), 100.)];
        let (decisions, visible) = crate::watch_bot::history::preview_visibility(
            root.to_str().unwrap(),
            "005930",
            "J",
            "2026-10-03T12:00:00Z".parse().unwrap(),
            &plan,
            &candles,
            &original,
            Default::default(),
        )
        .unwrap();
        assert_eq!(decisions[0].ts - candles[0].ts, 900);
        let plain = evaluate_graph_plan_with_prepared_cache(
            &plan,
            &row,
            &candles,
            None,
            &BTreeMap::new(),
            &cache,
        )
        .unwrap();
        let preview = evaluate_graph_plan_with_visibility(
            &plan,
            &row,
            &decisions,
            (&candles, &original),
            &visible,
            &cache,
        )
        .unwrap();
        println!(
            "B2 {at} plain={:?} auxiliary={:?}",
            plain.action, preview.action
        );
        assert_eq!(
            std::mem::discriminant(&plain.action),
            std::mem::discriminant(&expected)
        );
        assert_eq!(
            std::mem::discriminant(&preview.action),
            std::mem::discriminant(&expected),
            "auxiliary data must not move evaluation time"
        );
    }
    // Entry timestamps feed later holding-time rules and must retain the bar label too.
    let buy = build_plan(
        "bar_close".into(),
        BTreeMap::new(),
        BTreeMap::new(),
        Default::default(),
        vec![
            node(
                "trigger",
                "trigger",
                serde_json::json!({"trigger":"bar_close"}),
            ),
            node("buy", "action", serde_json::json!({"action":"buy"})),
        ],
        vec![RuntimeGraphEdge {
            source: "trigger".into(),
            target: "buy".into(),
            branch: None,
        }],
    )
    .unwrap();
    let candles = vec![bar(ts("2026-10-02T14:45:00+09:00"), 100.)];
    let (decisions, visible) = crate::watch_bot::history::preview_visibility(
        root.to_str().unwrap(),
        "005930",
        "J",
        "2026-10-03T12:00:00Z".parse().unwrap(),
        &buy,
        &candles,
        &original,
        Default::default(),
    )
    .unwrap();
    let signal = evaluate_graph_plan_with_visibility(
        &buy,
        &WatchBotStockRuntime::default(),
        &decisions,
        (&candles, &original),
        &visible,
        &cache,
    )
    .unwrap();
    assert!(matches!(signal.action, Action::Buy));
    assert_eq!(
        signal.post_fill_state_updates.get("entry_time"),
        Some(&Value::from(candles[0].ts))
    );
}

#[test]
fn degate_weekly_closed_value_appears_at_shared_period_end() {
    // No calendar files. A provider final weekly close is unavailable until
    // Sunday (the ISO week's last date) 16:00 UTC, not Friday or next Monday.
    let test_temp = crate::test_temp::TestTempDir::new("w4-weekly-no-calendar");
    let root = test_temp.path().to_path_buf();
    let close = ts("2026-10-04T16:00:00Z");
    let rows = vec![bar(day("2026-10-02"), 200.)];
    let source = RuntimeSeriesRef::new("kospi", "1w");
    let mut plan = plan("kospi", "1w", false, 0);
    let original = RuntimeSeriesContext {
        base_timeframe: "1m".into(),
        series: HashMap::from([(source.clone(), rows.clone())]),
        benchmarks: HashMap::from([("benchmark".into(), crate::graph_runtime::model::RuntimeBenchmarkSeries {
            requested_target: "kospi".into(), resolved_target: "kospi".into(),
            timeframe: "1w".into(), candles: rows.clone(),
        })]), ..Default::default()
    };
    for (end, expected) in [(close - 1, 0), (close, 1)] {
        let base = vec![bar(end - 60, 50.)];
        let (decisions, visible) = crate::watch_bot::history::preview_visibility(
            root.to_str().unwrap(), "005930", "J", DateTime::from_timestamp(close, 0).unwrap(),
            &plan, &base, &original, Default::default()).unwrap();
        assert_eq!(decisions[0].ts, end);
        assert_eq!(visible.series[&source][0], bar(close, 200.));
        assert_eq!(visible.benchmarks["benchmark"].candles, vec![bar(close, 200.)]);
        let outcome = replay_execute_preview_with_visibility(&plan, "005930", &base,
            Some(&original), Some((&decisions, &visible)), None).unwrap();
        assert_eq!(outcome.simulated_orders, expected, "end={end}");
        assert_eq!(outcome.replayed_bars, 1);
    }
    assert_eq!(original.series[&source], rows, "provider labels and prices stay intact");
    // A historical forming reference still cannot take this later final value.
    plan.nodes.get_mut("legacy_entry_condition_1").unwrap().data
        .insert("candle_reference".into(), serde_json::json!("forming"));
    assert_eq!(run(&root, "J", "1m", close - 61, source, rows, &plan).unwrap(), 0);
}
