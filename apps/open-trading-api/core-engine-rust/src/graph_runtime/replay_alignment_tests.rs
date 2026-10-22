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
fn fixture(tag: &str) -> std::path::PathBuf {
    let root = std::env::temp_dir().join(format!("sw-p25-f2-{tag}-{}", std::process::id()));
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
    root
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
    )?;
    replay_execute_preview_with_visibility(
        plan,
        "005930",
        &candles,
        Some(&original),
        Some((&decisions, &visible)),
    )
    .map(|result| result.simulated_orders)
}

#[test]
fn swint2_auxiliary_index_year_uses_closed_years_only() {
    let root = fixture("swint2-year");
    let rows = vec![bar(day("2024-01-01"), 100.), bar(day("2025-01-01"), 200.), bar(day("2026-01-01"), 300.)];
    for (threshold, expected) in [(150., 1), (250., 0)] {
        let mut plan = plan("spx", "1y", false, 0);
        plan.nodes.get_mut("legacy_entry_condition_1").unwrap().data.insert("right_value".into(), serde_json::json!(threshold));
        assert_eq!(run(&root, "J", "15m", ts("2026-10-02T14:00:00+09:00"),
            RuntimeSeriesRef::new("spx", "1y"), rows.clone(), &plan).unwrap(), expected,
            "annual visibility threshold={threshold}");
    }
    std::fs::remove_dir_all(root).unwrap();
}

#[test]
fn daily_base_cannot_see_same_date_us_daily_s1() {
    let root = fixture("s1");
    for direct in [false, true] {
        let plan = plan("spx", "1d", direct, 0);
        let rows = vec![bar(day("2026-10-01"), 100.), bar(day("2026-10-02"), 200.)];
        for (date, expected) in [("2026-10-02", 0), ("2026-10-05", 1)] {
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
        let error = run(
            &root.join("missing"),
            "J",
            "1d",
            day("2026-10-02"),
            RuntimeSeriesRef::new("spx", "1d"),
            rows,
            &plan,
        )
        .unwrap_err();
        assert_eq!(error, "봉 확정 달력 미확인");
    }
    std::fs::remove_dir_all(root).unwrap();
}

#[test]
fn longer_auxiliary_minutes_wait_for_end_s2() {
    let root = fixture("s2");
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
    std::fs::remove_dir_all(root).unwrap();
}

#[test]
fn period_and_divergence_visibility_table_s3_s4() {
    let root = fixture("table");
    // One table covers weekly/monthly completion and a pivot confirmed by a future bar.
    // KRX periods settle at 20:10 KST after the after-market (U-KH5, 2026-10-22):
    // the last NX 15m bar (19:45, settled 20:00) still cannot see them.
    for (tf, target, previous, current, before, after) in [
        (
            "1w",
            "kospi",
            "2026-09-25",
            "2026-10-02",
            "2026-10-02T19:45:00+09:00",
            "2026-10-05T08:00:00+09:00",
        ),
        (
            "1mo",
            "kospi",
            "2026-08-31",
            "2026-09-30",
            "2026-09-30T19:45:00+09:00",
            "2026-10-01T08:00:00+09:00",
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
    std::fs::remove_dir_all(root).unwrap();
}

#[test]
fn forming_daily_cannot_see_final_close_at_1000_b1() {
    let root = fixture("b1");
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
    std::fs::remove_dir_all(root).unwrap();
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
    let root = fixture("b2");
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
    std::fs::remove_dir_all(root).unwrap();
}
