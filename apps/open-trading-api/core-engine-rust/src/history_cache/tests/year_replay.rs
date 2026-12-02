// Sol WP3-B1 input/plan/assertion retained; fixture path and existing mock adapter only.
use super::*;
use std::collections::HashMap;
#[tokio::test]
async fn preview_replay_must_not_use_year_close_before_year_settlement() {
    use crate::graph_runtime::model::RuntimeSeriesContext;
    use crate::graph_runtime::model::{
        RuntimeGraphEdge, RuntimeGraphEntrypoint, RuntimeGraphNode, RuntimeGraphPlan,
        RuntimeSeriesRef,
    };
    use serde_json::json;
    let _guard = lock_owner_tests();
    let f: Value = serde_json::from_str(include_str!(
        "../../../../../../contracts/strategy/fixtures/F14-index-year.json"
    ))
    .unwrap();
    let mut p = MonthlyFixture {
        rows: f["months"].as_array().unwrap().iter().map(candle).collect(),
        verified: true,
    };
    let r = Request {
        key: Key {
            market: "us".into(),
            axis: "SPI".into(),
            symbol: "SPI@SPX".into(),
            timeframe: "Y".into(),
            adjusted: true,
            session: "regular".into(),
        },
        from: "2022-01-01".parse().unwrap(),
        to: "2024-12-31".parse().unwrap(),
        as_of: DateTime::from_timestamp(f["as_of"].as_i64().unwrap(), 0).unwrap(),
        min_bars: 1,
    };
    let test_temp = crate::test_temp::TestTempDir::new("independent-replay-no-store");
    let store = test_temp.path().join("store");
    let result = crate::history_cache::read(store.to_str().unwrap(), &r, &mut p)
        .await
        .unwrap();
    assert!(result.verified);
    let instant: DateTime<Utc> = "2024-07-01T16:00:00Z".parse().unwrap();
    let base = [Candle::new(instant.timestamp(), 100., 101., 99., 100., 10.)];
    let node = |id: &str, kind: &str, data: Value| RuntimeGraphNode {
        id: id.into(),
        kind: kind.into(),
        title: id.into(),
        data: data.as_object().unwrap().clone(),
    };
    let nodes = [
        node("trigger", "trigger", json!({"trigger":"bar_close"})),
        node(
            "year",
            "indicator",
            json!({"alias":"yclose","indicator_id":"price_source","output":"close","series_target":"spx","series_timeframe":"1y"}),
        ),
        node(
            "gate",
            "condition",
            json!({"mode":"expression","expression":"yclose > 128"}),
        ),
        node("buy", "action", json!({"action":"buy"})),
    ];
    let edges = [
        RuntimeGraphEdge {
            source: "trigger".into(),
            target: "gate".into(),
            branch: None,
        },
        RuntimeGraphEdge {
            source: "gate".into(),
            target: "buy".into(),
            branch: Some("true".into()),
        },
    ];
    let mut incoming = HashMap::<String, Vec<RuntimeGraphEdge>>::new();
    let mut outgoing = HashMap::<String, Vec<RuntimeGraphEdge>>::new();
    for edge in edges {
        incoming
            .entry(edge.target.clone())
            .or_default()
            .push(edge.clone());
        outgoing.entry(edge.source.clone()).or_default().push(edge);
    }
    let plan = RuntimeGraphPlan {
        entrypoints: vec![RuntimeGraphEntrypoint {
            id: "trigger".into(),
            trigger: "bar_close".into(),
        }],
        params: Default::default(),
        state_defaults: Default::default(),
        risk: Default::default(),
        position_sizing: None,
        nodes: nodes.into_iter().map(|n| (n.id.clone(), n)).collect(),
        incoming,
        outgoing,
    };
    // This is exactly history::context's Bar -> Candle conversion. The actual
    // main preview calls replay_execute_preview_with_context on this snapshot.
    let full = RuntimeSeriesContext {
        base_timeframe: "1d".into(),
        series: HashMap::from([(
            RuntimeSeriesRef::new("spx", "1y"),
            result.bars.iter().map(|b| b.candle).collect(),
        )]),
        ..Default::default()
    };
    let cutoff = RuntimeSeriesContext {
        base_timeframe: "1d".into(),
        series: HashMap::from([(
            RuntimeSeriesRef::new("spx", "1y"),
            result
                .bars
                .iter()
                .filter(|b| b.settlement_at <= instant.timestamp())
                .map(|b| b.candle)
                .collect(),
        )]),
        ..Default::default()
    };
    let get = |ctx: &RuntimeSeriesContext| {
        let mut cache = crate::graph_runtime::interpreter::build_replay_indicator_cache(
            &plan,
            &base,
            Some(ctx),
        );
        cache.for_prefix(&plan, &base, Some(ctx))["yclose"][0]
    };
    let observed = crate::graph_runtime::replay::replay_execute_preview_with_context(
        &plan,
        "AAPL",
        &base,
        Some(&full),
    )
    .unwrap();
    let expected = crate::graph_runtime::replay::replay_execute_preview_with_context(
        &plan,
        "AAPL",
        &base,
        Some(&cutoff),
    )
    .unwrap();
    println!("WP3-B1 replay_at={} annual2024_visible_at={} full_value={} cutoff_value={} actual={:?} expected={:?} actual_orders={} expected_orders={}",instant,closed_at(2024).unwrap(),get(&full),get(&cutoff),observed.action,expected.action,observed.simulated_orders,expected.simulated_orders);
    assert_eq!(
        std::mem::discriminant(&observed.action),
        std::mem::discriminant(&expected.action),
        "미리보기는 해당 replay 봉 시각에 형성 중인 연도의 종가를 읽으면 안 된다"
    );
    assert_eq!(get(&full), 123.);
    assert!(matches!(observed.action, crate::strategy::Action::Hold));
    assert_eq!(observed.simulated_orders, 0);
    // The watch-bot calls this live evaluator with the current closed snapshot.
    // Its base candle's old label must not activate the preview-only boundary.
    let row = crate::watch_bot::WatchBotStockRuntime::default();
    let live = crate::graph_runtime::interpreter::evaluate_graph_plan_with_context(
        &plan,
        &row,
        &base,
        Some(&full),
        &Default::default(),
    )
    .unwrap();
    println!(
        "WP3-F1 live action={:?}; replay close={}",
        live.action,
        get(&full)
    );
    assert!(matches!(live.action, crate::strategy::Action::Buy));
}

#[test]
fn annual_benchmark_preview_waits_for_completion() {
    use crate::graph_runtime::{
        interpreter::build_replay_indicator_cache,
        model::{
            RuntimeBenchmarkSeries, RuntimeGraphNode, RuntimeGraphPlan, RuntimeSeriesContext,
            RuntimeSeriesRef,
        },
    };
    let years: Vec<_> = fixture()["expected"]
        .as_array()
        .unwrap()
        .iter()
        .map(candle)
        .collect();
    let node = RuntimeGraphNode {
        id: "beta".into(), kind: "indicator".into(), title: "beta".into(),
        data: json!({"alias":"beta", "indicator_id":"beta", "series_timeframe":"1y", "params":{"period":2}}).as_object().unwrap().clone(),
    };
    let plan = RuntimeGraphPlan {
        nodes: HashMap::from([(node.id.clone(), node)]),
        entrypoints: vec![],
        params: Default::default(),
        state_defaults: Default::default(),
        risk: Default::default(),
        position_sizing: None,
        incoming: Default::default(),
        outgoing: Default::default(),
    };
    let context = RuntimeSeriesContext {
        base_timeframe: "1d".into(),
        series: HashMap::from([(RuntimeSeriesRef::new("self", "1y"), years.clone())]),
        benchmarks: HashMap::from([(
            "beta".into(),
            RuntimeBenchmarkSeries {
                requested_target: "auto".into(),
                resolved_target: "spx".into(),
                timeframe: "1y".into(),
                candles: years,
            },
        )]),
        ..Default::default()
    };
    let base: Vec<_> = ["2024-07-01T16:00:00Z", "2024-12-31T21:00:00Z"]
        .iter()
        .map(|s| {
            Candle::new(
                s.parse::<DateTime<Utc>>().unwrap().timestamp(),
                100.,
                101.,
                99.,
                100.,
                10.,
            )
        })
        .collect();
    let mut cache = build_replay_indicator_cache(&plan, &base, Some(&context));
    let before = cache.for_prefix(&plan, &base[..1], Some(&context))["beta"][0];
    let after = cache.for_prefix(&plan, &base, Some(&context))["beta"][1];
    println!("WP3-F1 benchmark before={before} after={after}");
    assert!(before.is_nan(), "2024 benchmark close is not yet visible");
    assert!(
        (after - 1.).abs() < 1e-12,
        "completed pairs must still match by date label"
    );
}
