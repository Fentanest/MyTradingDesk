//! Synthetic store input and broker loopback; no operational data or orders.
use super::*;
use chrono::{Datelike, NaiveDate};
use std::sync::atomic::{AtomicBool, Ordering};

// history_tests.rs is compiled only as the test module declared by history.rs,
// so this shared fixture helper needs no extra cfg attribute on the function.
async fn seed_fixture_workspace(
    manager: &WatchBotManager,
    mut workspace: WatchBotWorkspaceFile,
    mut job: WatchBotPersistedJob,
) {
    observation_inputs::fixture_activated(&mut job);
    upsert_workspace_job(&mut workspace, job);
    manager.inner.lock().await.workspaces.insert(
        workspace_key("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN),
        workspace,
    );
}

#[tokio::test]
async fn split_p3b_store_cache_signals_health_recovery_and_all_series() {
    let _owner_test_guard = crate::history_cache::lock_owner_tests();
    let now: chrono::DateTime<Utc> = "2026-10-03T00:00:00Z".parse().unwrap();
    let test_temp = crate::test_temp::TestTempDir::new("split-p3b-history");
    let root = test_temp.path().to_path_buf();
    std::fs::create_dir_all(root.join("candle-store/krx/D")).unwrap();
    let csv = include_str!("../../tests/fixtures/split-p3b/store-daily.csv");
    let path = root.join("candle-store/krx/D/005930.csv");
    std::fs::write(&path, csv).unwrap();
    let bars: Vec<_> = std::fs::read_to_string(&path)
        .unwrap()
        .lines()
        .map(|line| {
            let values: Vec<f64> = line.split(',').map(|v| v.parse().unwrap()).collect();
            crate::candle::Candle::new(
                values[0] as i64,
                values[1],
                values[2],
                values[3],
                values[4],
                values[5],
            )
        })
        .collect();
    let mut entries = Vec::new();
    let mut date = now.date_naive() - chrono::Duration::days(400);
    while date <= now.date_naive() {
        entries.push(if date.weekday().num_days_from_monday() < 5 {
            crate::candle_expectations::tests::ordinary("kr", "krx", date)
        } else {
            crate::candle_expectations::tests::entry(
                "kr",
                "krx",
                date,
                crate::candle_expectations::CalendarState::ConfirmedClosed,
            )
        });
        date = date.succ_opt().unwrap();
    }
    crate::wts_calendar::write_fixture(&root, entries.clone());
    std::fs::create_dir_all(root.join("shared/market-calendar")).unwrap();
    std::fs::write(root.join("shared/market-calendar/market-ledger.json"), serde_json::to_vec(&serde_json::json!({"schema_version":2,"generated_at":now.to_rfc3339(),"entries":entries})).unwrap()).unwrap();
    std::fs::create_dir_all(root.join("shared/catalog/kr")).unwrap();
    std::fs::write(
        root.join("shared/catalog/kr/symbols.json"),
        r#"[{"code":"005930","name":"fixture","market":"KOSPI"}]"#,
    )
    .unwrap();
    let failed = Arc::new(AtomicBool::new(false));
    let app = axum::Router::new().route("/internal/candle-ingestion/history-cache/:symbol", axum::routing::get({
        let bars = bars.clone(); let failed = failed.clone();
        move |axum::extract::Path(symbol): axum::extract::Path<String>, axum::extract::Query(q): axum::extract::Query<HashMap<String,String>>| {
            let bars = bars.clone(); let failed = failed.clone();
            async move {
                if failed.load(Ordering::SeqCst) { return (axum::http::StatusCode::SERVICE_UNAVAILABLE, axum::Json(serde_json::json!({}))); }
                assert_eq!(q["axis"], "J"); assert_eq!(q["period"], "D");
                let from = NaiveDate::parse_from_str(&q["from"], "%Y%m%d").unwrap();
                let to = NaiveDate::parse_from_str(&q["to"], "%Y%m%d").unwrap();
                let rows: Vec<_> = bars.iter().filter_map(|c| {
                    let d = chrono::DateTime::from_timestamp(c.ts,0).unwrap().date_naive();
                    if d < from || d > to { return None; }
                    let mut row = serde_json::json!({"stck_bsop_date":d.format("%Y%m%d").to_string(), "stck_oprc":c.open,"stck_hgpr":c.high,"stck_lwpr":c.low,"stck_clpr":c.close,"acml_vol":c.volume});
                    if symbol == "0001" || symbol == "2001" { row["bstp_nmix_oprc"]=c.open.into(); row["bstp_nmix_hgpr"]=c.high.into(); row["bstp_nmix_lwpr"]=c.low.into(); row["bstp_nmix_prpr"]=c.close.into(); }
                    Some(row)
                }).collect();
                (axum::http::StatusCode::OK, axum::Json(serde_json::json!({"rt_cd":"0","output2":rows})))
            }
        }
    }));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move {
        axum::serve(listener, app).await.unwrap();
    });
    let state = Arc::new(crate::series_fetch::tests::n7f_test_state(&root, &url));
    assert!(
        healthy_candles(&state, "005930", "kospi", "1y", "J", now, 3, None)
            .await
            .unwrap_err()
            .contains("연봉 벤치마크")
    );
    let baseline = bars.clone();
    let config: WatchBotJobConfig = serde_json::from_value(serde_json::json!({
        "id":"parity", "name":"parity", "strategy_name":"fixture", "signal_timeframe":"1d"
    }))
    .unwrap();
    let runtime = ResolvedJobRuntime::Legacy {
        risk: Default::default(), position_sizing: None,
        entry: Some(
            crate::dsl::parse_condition("sma(5) > sma(20)", crate::dsl::Logic::And).unwrap(),
        ),
        trading: Some(
            crate::dsl::parse_condition("close > sma(20)", crate::dsl::Logic::And).unwrap(),
        ),
        exit: Some(crate::dsl::parse_condition("rsi(14) > 50", crate::dsl::Logic::And).unwrap()),
    };
    let minimum = runtime_minimum(&runtime, &config).unwrap();
    let mut response = fetch(&state, "005930", "self", "1d", "J", now, minimum, None)
        .await
        .unwrap();
    entry_health(&response).unwrap();
    let cached: Vec<_> = response.bars.iter().map(|b| b.candle).collect();
    assert_eq!(baseline, cached);
    // Friday 2026-10-02 is closed at UTC date +16h, before Saturday 00:00Z.
    let closed_candles: Vec<_> = response.bars.iter().filter(|bar| bar.state == PeriodState::Closed).map(|bar| bar.candle).collect();
    let closed_count = closed_candles.len();
    assert_eq!(closed_count, 286);
    assert_eq!(closed_count, cached.len());
    assert_eq!(response.bars.last().unwrap().state, PeriodState::Closed);
    // Consume health and each entry flag independently; never derive health
    // from row count (all these responses still contain the full fixture).
    response.block_new_buy = true;
    assert!(entry_health(&response).is_err());
    response.block_new_buy = false;
    response.block_additional_entry = true;
    assert!(entry_health(&response).is_err());
    response.block_additional_entry = false;
    for health in [
        crate::history_cache::Health::Gap,
        crate::history_cache::Health::NoTrade,
        crate::history_cache::Health::ProviderNotProvided,
        crate::history_cache::Health::Unverified,
    ] {
        response.health = health;
        assert!(entry_health(&response).is_err());
    }
    response.health = crate::history_cache::Health::Healthy;
    entry_health(&response).unwrap();
    // Same watch-bot closed-bar selection and three representative strategies:
    // trend entry, staged scale-in, oscillator exit. Each must actually signal.
    for (expression, holding, expected) in [
        ("sma(5) > sma(20)", 0, "BUY"),
        ("close > sma(20)", 10, "BUY"),
        ("rsi(14) > 50", 10, "SELL"),
    ] {
        let condition = crate::dsl::parse_condition(expression, crate::dsl::Logic::And).unwrap();
        let evaluate = |input: &[crate::candle::Candle]| {
            let (entry, trading, exit) = if holding == 0 {
                (Some(&condition), None, None)
            } else if expected == "SELL" {
                (None, None, Some(&condition))
            } else {
                (None, Some(&condition), None)
            };
            strategy::evaluate_staged("005930", input, entry, trading, exit, holding)
        };
        let old = evaluate(&baseline);
        let new = evaluate(&closed_candles);
        assert_eq!(
            serde_json::to_value(&old).unwrap(),
            serde_json::to_value(&new).unwrap()
        );
        assert_eq!(action_label(&new.action), expected);
        println!("SPLIT-P3B parity {expression}: {expected}");
    }
    // Both auxiliary index and beta benchmark go through the same cache.
    let nodes = [
        (
            "aux",
            "sma",
            serde_json::json!({"series_target":"kospi200","series_timeframe":"1d"}),
        ),
        (
            "beta",
            "beta",
            serde_json::json!({"benchmark_target":"kospi","params":{"period":2}}),
        ),
    ]
    .into_iter()
    .map(|(id, indicator, extra)| {
        let mut data = extra.as_object().unwrap().clone();
        data.insert("indicator_id".into(), indicator.into());
        (
            id.into(),
            crate::graph_runtime::model::RuntimeGraphNode {
                id: id.into(),
                kind: "indicator".into(),
                title: id.into(),
                data,
            },
        )
    })
    .collect();
    let plan = crate::graph_runtime::model::RuntimeGraphPlan {
        entrypoints: vec![],
        params: Default::default(),
        state_defaults: Default::default(),
        risk: Default::default(),
        position_sizing: None,
        nodes,
        incoming: Default::default(),
        outgoing: Default::default(),
    };
    // D38: the actual preview handler passes 241 with this admitted history,
    // and reports the actual count when the requested period exceeds it.
    assert!(cached.len() >= 241);
    for period in [241, cached.len() + 1] {
        let request = serde_json::from_value(serde_json::json!({
            "stocks":["005930"], "signal_timeframe":"1d", "market_session":"J",
            "builder_state":{"algorithm":{"graph":{"nodes":[{
                "id":"average", "kind":"indicator", "title":"평균",
                "data":{"indicator_id":"sma", "params":{"period":period}}
            }]}}}
        })).unwrap();
        let preview = crate::execute_strategy_at(state.clone(), request, now).await.0;
        if period == 241 {
            assert_eq!(preview["fetched"], serde_json::json!(["005930"]));
            assert_eq!(preview["warnings"], serde_json::json!([]), "{preview}");
        } else {
            assert_eq!(preview["results"][0]["reason"], format!("봉 부족(확보 {}봉)", closed_count));
        }
    }
    let context = context(
        &state,
        crate::series_fetch::RuntimeSeriesContextRequest {
            plan: &plan,
            symbol: "005930",
            base_timeframe: "1d",
            base_candles: &cached,
            market_session: Some("J"),
            feed_batch: None,
            now,
            us_daily_signal_timing: Default::default(),
            base_clocks: None,
        },
        None,
        None,
    )
    .await
    .unwrap();
    let auxiliary =
        &context.series[&crate::graph_runtime::model::RuntimeSeriesRef::new("kospi200", "1d")];
    assert!(auxiliary.len() >= 20);
    assert_eq!(auxiliary, &cached[cached.len() - auxiliary.len()..]);
    assert!(
        context.benchmark_errors.is_empty(),
        "{:?}",
        context.benchmark_errors
    );
    let benchmark = &context.benchmarks["beta"].candles;
    assert!(benchmark.len() >= 3);
    assert_eq!(benchmark, &cached[cached.len() - benchmark.len()..]);
    // Destroy the store and seed a misleading shared/preview value. Neither is
    // consulted by the held-series path after a broker cache validation failure.
    std::fs::write(&path, "corrupt,store\n").unwrap();
    state
        .candles
        .put(
            &crate::series_fetch::session_candle_cache_key("J", "005930", "1d"),
            bars.clone(),
        )
        .unwrap();
    failed.store(true, Ordering::SeqCst);
    let activation: WatchBotJobConfig = serde_json::from_value(serde_json::json!({
        "id":"activation", "name":"fixture", "strategy_kind":"graph", "strategy_name":"fixture",
        "market_session":"J", "stocks":[{"code":"005930"}],
        "builder_state":{"algorithm":{"graph":{
            "entryTrigger":"bar_close",
            "nodes":[
                {"id":"trigger","kind":"trigger","data":{"trigger":"bar_close"}},
                {"id":"buy","kind":"action","data":{"action":"buy"}},
                {"id":"beta","kind":"indicator","data":{"indicator_id":"beta","benchmark_target":"kospi","params":{"period":2}}}
            ], "edges":[{"source":"trigger","target":"buy"}]
        }}}
    })).unwrap();
    let resolutions =
        crate::watch_bot::decision::benchmark_capability_snapshot(&state, &activation).unwrap();
    assert_eq!(
        resolutions.get("005930/beta").map(String::as_str),
        Some("kospi"),
        "failed historical cache must not prevent starting the protection loop"
    );

    let unhealthy = fetch(&state, "005930", "self", "1d", "J", now, minimum, None)
        .await
        .unwrap();
    assert_eq!(unhealthy.health, crate::history_cache::Health::QueryFailed);
    assert!(
        healthy_candles(&state, "005930", "self", "1d", "J", now, 61, None)
            .await
            .is_err()
    );
    let buy = strategy::SignalResult {
        code: "005930".into(),
        name: "fixture".into(),
        action: strategy::Action::Buy,
        strength: 1.0,
        reason: "fixture".into(),
    };
    assert!(matches!(
        crate::watch_bot::freshness::entry_signal(buy.clone(), &entry_health(&unhealthy), true)
            .action,
        strategy::Action::Hold
    ));
    let config: WatchBotJobConfig=serde_json::from_value(serde_json::json!({"id":"fixture","name":"fixture","strategy_name":"fixture","dry_run":true,"protective_stop_price":95.0})).unwrap();
    let mut row: WatchBotStockRuntime = serde_json::from_value(
        serde_json::json!({"code":"005930","strategy_qty":10,"broker_stop_order_no":"native-stop"}),
    )
    .unwrap();
    let quote = GatewayBatchPrice {
        price: 90.0,
        recv_ts: now.timestamp_millis(),
        ..Default::default()
    };
    let mut alerts = std::collections::HashSet::new();
    let mut events = vec![];
    assert!(crate::watch_bot::freshness::observe_protection(
        &mut row,
        &config,
        Some(&quote),
        now,
        &mut events,
        &mut alerts
    )
    .is_some());
    assert!(crate::watch_bot::freshness::observe_protection(
        &mut row,
        &config,
        None,
        now,
        &mut events,
        &mut alerts
    )
    .is_none());
    assert_eq!(row.broker_stop_order_no.as_deref(), Some("native-stop"));
    failed.store(false, Ordering::SeqCst);
    let recovered = fetch(&state, "005930", "self", "1d", "J", now, minimum, None)
        .await
        .unwrap();
    assert!(matches!(
        crate::watch_bot::freshness::entry_signal(buy, &entry_health(&recovered), true).action,
        strategy::Action::Buy
    ));
    assert_eq!(
        healthy_candles(&state, "005930", "self", "1d", "J", now, minimum, None)
            .await
            .unwrap(),
        closed_candles
    );
    println!("SPLIT-P3B primary/aux/benchmark/held: cache only; failure blocks entry, live stop remains, next evaluation recovers");
    server.abort();
}

#[test]
fn split_p3b_benchmark_coordinates_and_session() {
    for (target, symbol, axis) in [
        ("kospi", "0001", "J"),
        ("kosdaq", "1001", "J"),
        ("kospi200", "2001", "J"),
        ("nasdaq", "NAS@IXIC", "NAS"),
        ("dow", "DJI@DJI", "DJI"),
        ("spx", "SPI@SPX", "SPI"),
    ] {
        let key = coordinate("/unused", "005930", target, "1d", "regular").unwrap();
        assert_eq!(
            (
                key.symbol.as_str(),
                key.axis.as_str(),
                key.timeframe.as_str()
            ),
            (symbol, axis, "D")
        );
    }
    assert!(crate::series_fetch::validate_benchmark_session(
        crate::graph_runtime::model::RuntimeBenchmarkMarket::Kospi,
        "1m",
        Some("NX")
    )
    .is_err());

    // KR·US shared index session rule (WTS #158):
    // - Intraday index series are rejected explicitly outside regular session.
    // - Daily/period index series map to the official regular coordinate ("J" / "regular").
    for session in ["premarket", "after", "daytime"] {
        let err = coordinate("/unused", "AAPL", "comp", "1m", session).unwrap_err();
        assert!(err.contains("정규장(regular)"), "session={session} err={err}");
        let daily = coordinate("/unused", "AAPL", "spx", "1d", session).unwrap();
        assert_eq!(daily.session, "regular");
        assert_eq!(daily.timeframe, "D");
    }
    let regular_us = coordinate("/unused", "AAPL", "comp", "1m", "regular").unwrap();
    assert_eq!((regular_us.symbol.as_str(), regular_us.session.as_str()), ("NAS@IXIC", "regular"));
    for session in ["NX", "UN"] {
        let err = coordinate("/unused", "005930", "kospi", "1m", session).unwrap_err();
        assert!(err.contains("정규장(J)"), "session={session} err={err}");
        let daily = coordinate("/unused", "005930", "kospi", "1d", session).unwrap();
        assert_eq!(daily.session, "J");
        assert_eq!(daily.timeframe, "D");
    }
}

#[tokio::test]
async fn split_p3b_f2_b2_protection_between_slow_history_cycles() {
    let _owner_test_guard = crate::history_cache::lock_owner_tests();
    use std::sync::atomic::{AtomicI64, AtomicUsize};
    let test_temp = crate::test_temp::TestTempDir::new("p3b-f2-protection");
    let root = test_temp.path().to_path_buf();
    let now: chrono::DateTime<Utc> = "2026-10-02T01:00:00Z".parse().unwrap();
    let today = now.with_timezone(&crate::util::kst_offset()).date_naive();
    let mut entries = Vec::new();
    for ago in (0..400).rev() {
        let date = today - chrono::Duration::days(ago);
        entries.push(if date.weekday().num_days_from_monday() < 5 {
            crate::candle_expectations::tests::ordinary("kr", "krx", date)
        } else {
            crate::candle_expectations::tests::entry(
                "kr",
                "krx",
                date,
                crate::candle_expectations::CalendarState::ConfirmedClosed,
            )
        });
    }
    crate::wts_calendar::write_fixture(&root, entries);
    let history_started = Arc::new(AtomicI64::new(0));
    let writes = Arc::new(AtomicUsize::new(0));
    let quote_cycle = Arc::new(AtomicUsize::new(0));
    let history_symbols = Arc::new(std::sync::Mutex::new(Vec::new()));
    let app = axum::Router::new().fallback({
        let history_started = history_started.clone();
        let writes = writes.clone();
        let history_symbols = history_symbols.clone();
        let quote_cycle = quote_cycle.clone();
        move |request: axum::extract::Request| {
            let history_started = history_started.clone();
            let writes = writes.clone();
            let history_symbols = history_symbols.clone();
            let quote_cycle = quote_cycle.clone();
            async move {
                if request.method() != axum::http::Method::GET {
                    writes.fetch_add(1, Ordering::SeqCst);
                }
                let value = if request.uri().path() == "/api/markets/realtime/prices" {
                    serde_json::json!({"quotes":[
                        {"code":"000660","price":if quote_cycle.load(Ordering::SeqCst) == 0 { 100.0 } else {90.0},"recv_ts":Utc::now().timestamp_millis()},
                        {"code":"005930","price":90.0,"recv_ts":Utc::now().timestamp_millis()},
                        {"code":"035420","price":100.0,"recv_ts":Utc::now().timestamp_millis()}]})
                } else if request.uri().path().contains("/history-cache/")
                    && request.uri().path().rsplit('/').next().is_some_and(|symbol|
                        symbol == "005930" || (symbol == "000660" && quote_cycle.load(Ordering::SeqCst) == 1))
                {
                    // W8-a: a dry-run protective SELL needs a verified recent bar like a
                    // live one, so the protected (breaching) position's bars are answered
                    // at once. Every other symbol, and 000660 until it breaches, keeps the
                    // slow provider: the F1 ordering assertions below are unchanged.
                    super::w1_safety_tests::fresh_daily_history(request.uri(), "20261001", 90.0)
                } else if request.uri().path().contains("/history-cache/") {
                    history_symbols
                        .lock()
                        .unwrap()
                        .push(request.uri().path().to_string());
                    history_started.store(Utc::now().timestamp_millis(), Ordering::SeqCst);
                    tokio::time::sleep(std::time::Duration::from_secs(11)).await;
                    serde_json::json!({"rt_cd":"1"})
                } else {
                    serde_json::json!({})
                };
                axum::Json(value)
            }
        }
    });
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move {
        axum::serve(listener, app).await.unwrap();
    });
    let state = Arc::new(crate::series_fetch::tests::n7f_test_state(&root, &url));
    let manager = state.watch_bot.clone();
    let job: WatchBotPersistedJob = serde_json::from_value(serde_json::json!({
        "config":{"id":"f1","name":"f1","strategy_name":"fixture","strategy_kind":"graph",
            "execution_provider":"ls","market_session":"J","dry_run":true,"allow_overnight":true,
            "protective_stop_price":95.0,"risk_policy":{"max_pair_correlation":0.8},
            "stocks":[{"code":"000660"},{"code":"005930"},{"code":"035420"}],
            "builder_state":{"algorithm":{"graph":{"entryTrigger":"bar_close","nodes":[
                {"id":"trigger","kind":"trigger","data":{"trigger":"bar_close"}},
                {"id":"buy","kind":"action","data":{"action":"buy"}}],
                "edges":[{"source":"trigger","target":"buy"}]}}}},
        "stocks":[{"code":"000660","strategy_qty":10,"strategy_avg_entry_price":100.0},{"code":"005930","strategy_qty":10,"strategy_avg_entry_price":100.0},{"code":"035420"}]
    })).unwrap();
    let mut workspace = empty_workspace("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN);
    upsert_workspace_job(&mut workspace, job);
    manager.inner.lock().await.workspaces.insert(
        workspace_key("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN),
        workspace,
    );
    let mut protection_times = Vec::new();
    let mut protection_cycle_times = Vec::new();
    let mut advanced_requests = 0;
    tokio::time::pause();
    for cycle in 0..2 {
        quote_cycle.store(cycle, Ordering::SeqCst);
        let started = Utc::now().timestamp_millis();
        protection_cycle_times.push(tokio::time::Instant::now());
        let evaluation = TEST_CANDLE_NOW.scope(
            now,
            manager.evaluate_job_once(
                state.clone(),
                "fixture",
                "prod",
                WATCH_BOT_WORKSPACE_KIND_DRY_RUN,
                "f1",
            ),
        );
        tokio::pin!(evaluation);
        // Keep the paused runtime runnable while loopback I/O is pending. Only
        // expire the 3s budget after the 11s provider has actually started.
        loop {
            tokio::select! {
                result = &mut evaluation => { result.unwrap(); break; }
                _ = tokio::task::yield_now() => {
                    let requests = history_symbols.lock().unwrap().len();
                    if requests > advanced_requests {
                        advanced_requests = requests;
                        // Timer deadlines round up to the next millisecond.
                        tokio::time::advance(CYCLE_HISTORY_BUDGET + std::time::Duration::from_millis(1)).await;
                    }
                }
            }
        }
        let snapshot = manager
            .workspace_snapshot("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN)
            .await;
        let job = &snapshot.jobs[0];
        assert_eq!(job.fills.len(), cycle + 1, "{:?}", job.events);
        let fill = job.fills.first().unwrap();
        assert_eq!(
            fill.stock_code,
            if cycle == 0 { "005930" } else { "000660" }
        );
        assert_eq!(fill.side, "SELL");
        let filled = chrono::DateTime::parse_from_rfc3339(&fill.timestamp)
            .unwrap()
            .timestamp_millis();
        assert!(filled - started < 10_000);
        assert!(history_started.load(Ordering::SeqCst) >= filled);
        protection_times.push(filled);
        assert!(
            Utc::now().timestamp_millis() - started
                < crate::watch_bot::gateway::WATCH_BOT_PRICE_MAX_AGE_MILLIS
        );
        assert!(job
            .stocks
            .iter()
            .filter(|r| r.code != "005930")
            .all(|r| r.last_signal_action.as_deref() != Some("BUY")));
        assert_eq!(writes.load(Ordering::SeqCst), 0);
        println!(
            "R2-B2 dry SELL={}ms, historical request starts={}ms, slow provider=11s, broker writes=0",
            filled - started,
            history_started.load(Ordering::SeqCst) - started
        );
    }
    assert!(
        protection_times
            .windows(2)
            .all(|p| p[1] - p[0] < crate::watch_bot::gateway::WATCH_BOT_PRICE_MAX_AGE_MILLIS),
        "{protection_times:?}"
    );
    assert!(protection_cycle_times.windows(2).all(|p| {
        let interval = p[1] - p[0];
        interval == CYCLE_HISTORY_BUDGET + std::time::Duration::from_millis(1)
            && interval.as_millis()
                < crate::watch_bot::gateway::WATCH_BOT_PRICE_MAX_AGE_MILLIS as u128
    }));
    let symbols = history_symbols.lock().unwrap();
    assert_eq!(
        symbols.len(),
        2,
        "remaining symbols must defer without another slow call: {symbols:?}"
    );
    // F4: after the first slow symbol, the next cycle resumes the first
    // untouched eligible row. Quote-only protection still ran before both.
    assert!(
        symbols[0].ends_with("000660") && symbols[1].ends_with("035420"),
        "{symbols:?}"
    );
    println!("R2-B2 protection timestamps={protection_times:?}; cycle history budget=3s; multiple slow symbols; writes=0");
    server.abort();
    let _ = server.await;
}

#[tokio::test]
async fn split_p3b_f2_b1_recursive_warmup_matches_store() {
    let _owner_test_guard = crate::history_cache::lock_owner_tests();
    let now: chrono::DateTime<Utc> = "2026-10-03T00:00:00Z".parse().unwrap();
    let test_temp = crate::test_temp::TestTempDir::new("split-p3b-f2-warmup");
    let root = test_temp.path().to_path_buf();
    std::fs::create_dir_all(root.join("candle-store/krx/D")).unwrap();
    let path = root.join("candle-store/krx/D/005930.csv");
    let mut csv = String::new();
    let mut d = now.date_naive() - chrono::Duration::days(400);
    let mut i = 0.0_f64;
    while d < now.date_naive() {
        if d.weekday().num_days_from_monday() < 5 {
            let c = 100.0 + 8.0 * (i / 6.0).sin() + 3.0 * (i / 2.3).cos() + i * 0.02;
            csv.push_str(&format!(
                "{},{},{},{},{},100\n",
                d.and_hms_opt(0, 0, 0).unwrap().and_utc().timestamp(),
                c,
                c + 1.0,
                c - 1.0,
                c
            ));
            i += 1.0;
        }
        d = d.succ_opt().unwrap();
    }
    std::fs::write(&path, csv).unwrap();
    let bars: Vec<_> = std::fs::read_to_string(&path)
        .unwrap()
        .lines()
        .map(|line| {
            let values: Vec<f64> = line.split(',').map(|v| v.parse().unwrap()).collect();
            crate::candle::Candle::new(
                values[0] as i64,
                values[1],
                values[2],
                values[3],
                values[4],
                values[5],
            )
        })
        .collect();
    let mut entries = Vec::new();
    let mut date = now.date_naive() - chrono::Duration::days(400);
    while date <= now.date_naive() {
        entries.push(if date.weekday().num_days_from_monday() < 5 {
            crate::candle_expectations::tests::ordinary("kr", "krx", date)
        } else {
            crate::candle_expectations::tests::entry(
                "kr",
                "krx",
                date,
                crate::candle_expectations::CalendarState::ConfirmedClosed,
            )
        });
        date = date.succ_opt().unwrap();
    }
    crate::wts_calendar::write_fixture(
        &root,
        entries
            .iter()
            .filter(|e| e.date >= "20260101".to_string())
            .cloned()
            .collect(),
    );
    std::fs::create_dir_all(root.join("shared/market-calendar")).unwrap();
    std::fs::write(root.join("shared/market-calendar/market-ledger.json"), serde_json::to_vec(&serde_json::json!({"schema_version":2,"generated_at":now.to_rfc3339(),"entries":entries})).unwrap()).unwrap();
    std::fs::create_dir_all(root.join("shared/catalog/kr")).unwrap();
    std::fs::write(
        root.join("shared/catalog/kr/symbols.json"),
        r#"[{"code":"005930","name":"fixture","market":"KOSPI"}]"#,
    )
    .unwrap();
    let failed = Arc::new(AtomicBool::new(false));
    let app = axum::Router::new().route("/internal/candle-ingestion/history-cache/:symbol", axum::routing::get({
        let bars = bars.clone(); let failed = failed.clone();
        move |axum::extract::Path(symbol): axum::extract::Path<String>, axum::extract::Query(q): axum::extract::Query<HashMap<String,String>>| {
            let bars = bars.clone(); let failed = failed.clone();
            async move {
                if failed.load(Ordering::SeqCst) { return (axum::http::StatusCode::SERVICE_UNAVAILABLE, axum::Json(serde_json::json!({}))); }
                assert_eq!(q["axis"], "J"); assert_eq!(q["period"], "D");
                let from = NaiveDate::parse_from_str(&q["from"], "%Y%m%d").unwrap();
                let to = NaiveDate::parse_from_str(&q["to"], "%Y%m%d").unwrap();
                let rows: Vec<_> = bars.iter().filter_map(|c| {
                    let d = chrono::DateTime::from_timestamp(c.ts,0).unwrap().date_naive();
                    if d < from || d > to { return None; }
                    let mut row = serde_json::json!({"stck_bsop_date":d.format("%Y%m%d").to_string(), "stck_oprc":c.open,"stck_hgpr":c.high,"stck_lwpr":c.low,"stck_clpr":c.close,"acml_vol":c.volume});
                    if symbol == "0001" || symbol == "2001" { row["bstp_nmix_oprc"]=c.open.into(); row["bstp_nmix_hgpr"]=c.high.into(); row["bstp_nmix_lwpr"]=c.low.into(); row["bstp_nmix_prpr"]=c.close.into(); }
                    Some(row)
                }).collect();
                (axum::http::StatusCode::OK, axum::Json(serde_json::json!({"rt_cd":"0","output2":rows})))
            }
        }
    }));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move {
        axum::serve(listener, app).await.unwrap();
    });
    let state = crate::series_fetch::tests::n7f_test_state(&root, &url);
    assert!(
        healthy_candles(&state, "005930", "kospi", "1y", "J", now, 3, None)
            .await
            .unwrap_err()
            .contains("연봉 벤치마크")
    );
    let baseline = bars.clone();
    let config: WatchBotJobConfig = serde_json::from_value(serde_json::json!({
        "id":"parity", "name":"parity", "strategy_name":"fixture", "signal_timeframe":"1d"
    }))
    .unwrap();
    for (name, expr) in [("rsi", "rsi(14)"), ("ema", "ema(20)")] {
        let probe =
            crate::dsl::parse_condition(&format!("{expr} > 0"), crate::dsl::Logic::And).unwrap();
        let runtime = ResolvedJobRuntime::Legacy {
        risk: Default::default(), position_sizing: None,
            entry: Some(probe),
            trading: None,
            exit: None,
        };
        let minimum = runtime_minimum(&runtime, &config).unwrap();
        let response = fetch(&state, "005930", "self", "1d", "J", now, minimum, None)
            .await
            .unwrap();
        entry_health(&response).unwrap();
        assert_eq!(response.continuity_from, None);
        let cached: Vec<_> = response.bars.iter().map(|b| b.candle).collect();
        assert_eq!(cached, baseline);
        let short_from = now.date_naive()
            - chrono::Duration::days(((minimum + (minimum / 10).max(2)) * 2) as i64);
        let short: Vec<_> = baseline
            .iter()
            .copied()
            .filter(|c| {
                c.ts >= short_from
                    .and_hms_opt(0, 0, 0)
                    .unwrap()
                    .and_utc()
                    .timestamp()
            })
            .collect();
        let value = |input: &[crate::candle::Candle]| {
            let closes: Vec<_> = input.iter().map(|c| c.close).collect();
            let values = if name == "rsi" {
                crate::indicators::rsi(&closes, 14)
            } else {
                crate::indicators::ema(&closes, 20)
            };
            *values.last().unwrap()
        };
        let full_value = value(&baseline);
        let short_value = value(&short);
        let threshold = (full_value + short_value) / 2.0;
        let condition = crate::dsl::parse_condition(
            &format!("{expr} > {threshold:.6}"),
            crate::dsl::Logic::And,
        )
        .unwrap();
        let evaluate = |input: &[crate::candle::Candle]| {
            strategy::evaluate_staged("005930", input, Some(&condition), None, None, 0)
        };
        assert_ne!(
            action_label(&evaluate(&baseline).action),
            action_label(&evaluate(&short).action)
        );
        assert_eq!(
            serde_json::to_value(evaluate(&baseline)).unwrap(),
            serde_json::to_value(evaluate(&cached)).unwrap()
        );
        println!("R2-B1 {expr}: runtime minimum={minimum}, store/cache bars={}, full={full_value:.6}, F1-short={short_value:.6}, action={}", cached.len(), action_label(&evaluate(&cached).action));
    }
    server.abort();
    let _ = server.await;
}

#[tokio::test]
async fn split_p3b_f3_minute_signal_tolerance() {
    let _owner_test_guard = crate::history_cache::lock_owner_tests();
    const RELATIVE_TOLERANCE: f64 = 1e-6;
    let now: chrono::DateTime<Utc> = "2026-10-03T00:00:00Z".parse().unwrap();
    let test_temp = crate::test_temp::TestTempDir::new("p3b-f3-parity");
    let root = test_temp.path().to_path_buf();
    let key = coordinate(root.to_str().unwrap(), "005930", "self", "1m", "J").unwrap();
    // The old reader requires physical coverage at the requested midnight.
    // Include the preceding trading day, as a real long store would.
    let from = request_start(&key, now.date_naive(), 1).pred_opt().unwrap();
    let mut entries = Vec::new();
    let mut date = from;
    while date <= now.date_naive() {
        entries.push(if date.weekday().num_days_from_monday() < 5 {
            crate::candle_expectations::tests::ordinary("kr", "krx", date)
        } else {
            crate::candle_expectations::tests::entry(
                "kr",
                "krx",
                date,
                crate::candle_expectations::CalendarState::ConfirmedClosed,
            )
        });
        date = date.succ_opt().unwrap();
    }
    crate::wts_calendar::write_fixture(&root, entries.clone());
    std::fs::create_dir_all(root.join("shared/market-calendar")).unwrap();
    std::fs::write(root.join("shared/market-calendar/market-ledger.json"),
        serde_json::to_vec(&serde_json::json!({"schema_version":2,"generated_at":now.to_rfc3339(),"entries":entries})).unwrap()).unwrap();
    std::fs::create_dir_all(root.join("shared/catalog/kr")).unwrap();
    std::fs::write(
        root.join("shared/catalog/kr/symbols.json"),
        r#"[{"code":"005930","name":"fixture","market":"KOSPI"}]"#,
    )
    .unwrap();
    let engine = crate::history_cache::expectation_engine(root.to_str().unwrap()).unwrap();
    let mut bars = Vec::new();
    let mut date = from;
    while date <= now.date_naive() {
        if let crate::candle_expectations::SlotOutcome::Available { slots, .. } =
            engine.expected_slots("J", date, "1m").unwrap()
        {
            for slot in slots
                .into_iter()
                .filter(|s| s.settled_at <= now.timestamp())
            {
                let i = bars.len() as f64;
                let close = 100.0 + i * 0.002 + 8.0 * (i / 60.0).sin();
                bars.push(Candle::new(
                    slot.ts,
                    close,
                    close + 1.0,
                    close - 1.0,
                    close,
                    100.0,
                ));
            }
        }
        date = date.succ_opt().unwrap();
    }
    std::fs::create_dir_all(root.join("candle-store/krx/1m")).unwrap();
    let csv: String = bars
        .iter()
        .map(|c| {
            format!(
                "{},{},{},{},{},{}\n",
                c.ts, c.open, c.high, c.low, c.close, c.volume
            )
        })
        .collect();
    std::fs::write(root.join("candle-store/krx/1m/005930.csv"), csv).unwrap();
    let queried_dates = Arc::new(std::sync::Mutex::new(Vec::new()));
    let app = axum::Router::new().route(
        "/internal/candle-ingestion/history-cache/:symbol",
        axum::routing::get({
            let bars = bars.clone();
            let queried_dates = queried_dates.clone();
            move |axum::extract::Query(q): axum::extract::Query<HashMap<String, String>>| {
                let bars = bars.clone();
                let queried_dates = queried_dates.clone();
                async move {
                    assert_eq!(q["period"], "1m");
                    let date = NaiveDate::parse_from_str(&q["from"], "%Y%m%d").unwrap();
                    queried_dates.lock().unwrap().push(date);
                    let rows: Vec<_> =
                        bars.iter()
                            .rev()
                            .filter_map(|c| {
                                let local = chrono::DateTime::from_timestamp(c.ts, 0)
                                    .unwrap()
                                    .with_timezone(&chrono_tz::Asia::Seoul);
                                let time = local.format("%H%M%S").to_string();
                                (local.date_naive() == date && time <= q["time"]).then(||
                        serde_json::json!({"stck_bsop_date":q["from"],"stck_cntg_hour":time,
                            "stck_oprc":c.open,"stck_hgpr":c.high,"stck_lwpr":c.low,
                            "stck_prpr":c.close,"cntg_vol":c.volume}))
                            })
                            .take(120)
                            .collect();
                    axum::Json(serde_json::json!({"rt_cd":"0","output2":rows}))
                }
            }
        }),
    );
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let state = crate::series_fetch::tests::n7f_test_state(&root, &url);
    let baseline = bars.clone();
    assert!(baseline.len() > crate::history_cache::MAX_BARS);
    let config: WatchBotJobConfig = serde_json::from_value(serde_json::json!({
        "id":"f3","name":"f3","strategy_name":"fixture","signal_timeframe":"1m"
    }))
    .unwrap();
    let condition = crate::dsl::parse_condition("ema(200) > 100", crate::dsl::Logic::And).unwrap();
    let runtime = ResolvedJobRuntime::Legacy {
        risk: Default::default(), position_sizing: None,
        entry: Some(condition.clone()),
        trading: None,
        exit: None,
    };
    let minimum = runtime_minimum(&runtime, &config).unwrap();
    let response = fetch(&state, "005930", "self", "1m", "J", now, minimum, None)
        .await
        .unwrap();
    entry_health(&response).unwrap();
    let cached: Vec<_> = response.bars.iter().map(|b| b.candle).collect();
    assert_eq!(cached.len(), crate::history_cache::MAX_BARS);
    assert_eq!(cached, baseline[baseline.len() - cached.len()..]);
    let cutoff_date = chrono::DateTime::from_timestamp(cached[0].ts, 0)
        .unwrap()
        .with_timezone(&chrono_tz::Asia::Seoul)
        .date_naive();
    assert_eq!(
        queried_dates.lock().unwrap().iter().min(),
        Some(&request_start(&key, now.date_naive(), 1))
    );
    let ema = |input: &[Candle]| {
        *crate::indicators::ema(&input.iter().map(|c| c.close).collect::<Vec<_>>(), 200)
            .last()
            .unwrap()
    };
    let full_value = ema(&baseline);
    let cache_value = ema(&cached);
    let relative_error = (full_value - cache_value).abs() / full_value.abs();
    assert!(relative_error <= RELATIVE_TOLERANCE, "{relative_error:e}");
    let evaluate = |input: &[Candle]| {
        strategy::evaluate_staged("005930", input, Some(&condition), None, None, 0)
    };
    assert_eq!(
        action_label(&evaluate(&baseline).action),
        action_label(&evaluate(&cached).action)
    );
    assert_eq!(action_label(&evaluate(&cached).action), "BUY");
    println!("F3 EMA200 full={} cache={} minimum={minimum} values={full_value:.12}/{cache_value:.12} relative_error={relative_error:e} tolerance={RELATIVE_TOLERANCE:e} signal=BUY cutoff={cutoff_date}", baseline.len(), cached.len());
    server.abort();
    let _ = server.await;
}

#[tokio::test]
async fn split_p3b_f3_strategy_above_capacity_blocks_entry_only() {
    let _owner_test_guard = crate::history_cache::lock_owner_tests();
    let now = Utc::now();
    let test_temp = crate::test_temp::TestTempDir::new("p3b-f3-limit");
    let root = test_temp.path().to_path_buf();
    // No calendar or provider exists: the explicit requirement guard must run first.
    let state = crate::series_fetch::tests::n7f_test_state(&root, "http://127.0.0.1:0");
    let config: WatchBotJobConfig = serde_json::from_value(serde_json::json!({
        "id":"f3","name":"f3","strategy_name":"fixture","signal_timeframe":"1m",
        "protective_stop_price":95.0
    }))
    .unwrap();
    let runtime = ResolvedJobRuntime::Legacy {
        risk: Default::default(), position_sizing: None,
        entry: Some(
            crate::dsl::parse_condition(
                &format!("ema({}) > 0", crate::history_cache::MAX_BARS),
                crate::dsl::Logic::And,
            )
            .unwrap(),
        ),
        trading: None,
        exit: None,
    };
    let minimum = runtime_minimum(&runtime, &config).unwrap();
    assert!(
        minimum > crate::history_cache::MAX_BARS,
        "warmup must not be clamped"
    );
    let error = fetch(&state, "005930", "self", "1m", "J", now, minimum, None)
        .await
        .unwrap_err();
    assert!(
        error.starts_with("과거 봉 한도로 준비 불가: 전략 요구 봉 수가 한도 초과"),
        "{error}"
    );
    let buy = strategy::SignalResult {
        code: "005930".into(),
        name: "fixture".into(),
        action: strategy::Action::Buy,
        strength: 1.0,
        reason: "fixture".into(),
    };
    let signal = crate::watch_bot::freshness::entry_signal(buy, &Err(error.clone()), true);
    assert!(matches!(signal.action, strategy::Action::Hold));
    assert_eq!(signal.reason, error);
    let mut row: WatchBotStockRuntime = serde_json::from_value(
        serde_json::json!({"code":"005930","strategy_qty":10,"strategy_avg_entry_price":100.0}),
    )
    .unwrap();
    let quote = GatewayBatchPrice {
        price: 90.0,
        recv_ts: now.timestamp_millis(),
        ..Default::default()
    };
    assert!(crate::watch_bot::freshness::observe_protection(
        &mut row,
        &config,
        Some(&quote),
        now,
        &mut Vec::new(),
        &mut std::collections::HashSet::new()
    )
    .is_some());
    println!("F3 {error}; BUY=HOLD; fresh quote protective stop remains active");
}

#[tokio::test]
async fn split_p3b_f4_b2_budget_rotation() {
    let _owner_test_guard = crate::history_cache::lock_owner_tests();
    use std::sync::atomic::AtomicUsize;
    let now: chrono::DateTime<Utc> = "2026-10-02T01:00:00Z".parse().unwrap();
    let test_temp = crate::test_temp::TestTempDir::new("p3b-f4-rotation");
    let root = test_temp.path().to_path_buf();
    let today = now.with_timezone(&crate::util::kst_offset()).date_naive();
    let mut entries = Vec::new();
    for ago in (0..20).rev() {
        let date = today - chrono::Duration::days(ago);
        entries.push(if date.weekday().num_days_from_monday() < 5 {
            crate::candle_expectations::tests::ordinary("kr", "krx", date)
        } else {
            crate::candle_expectations::tests::entry(
                "kr",
                "krx",
                date,
                crate::candle_expectations::CalendarState::ConfirmedClosed,
            )
        });
    }
    crate::wts_calendar::write_fixture(&root, entries);
    let cycle_no = Arc::new(AtomicUsize::new(0));
    let log = Arc::new(std::sync::Mutex::new(Vec::<(usize, String)>::new()));
    let app = axum::Router::new().fallback({
        let cycle_no = cycle_no.clone();
        let log = log.clone();
        move |request: axum::extract::Request| {
            let cycle_no = cycle_no.clone();
            let log = log.clone();
            async move {
                let value = if request.uri().path() == "/api/markets/realtime/prices" {
                    serde_json::json!({"quotes":[
                        {"code":"000660","price":100.0,"recv_ts":Utc::now().timestamp_millis()},
                        {"code":"005930","price":100.0,"recv_ts":Utc::now().timestamp_millis()},
                        {"code":"035420","price":100.0,"recv_ts":Utc::now().timestamp_millis()}]})
                } else if request.uri().path().contains("/history-cache/") {
                    let sym = request.uri().path().rsplit('/').next().unwrap().to_string();
                    log.lock()
                        .unwrap()
                        .push((cycle_no.load(Ordering::SeqCst), sym));
                    tokio::time::sleep(std::time::Duration::from_millis(1600)).await;
                    serde_json::json!({"rt_cd":"1"})
                } else {
                    serde_json::json!({})
                };
                axum::Json(value)
            }
        }
    });
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let state = Arc::new(crate::series_fetch::tests::n7f_test_state(&root, &url));
    let manager = state.watch_bot.clone();
    let job: WatchBotPersistedJob = serde_json::from_value(serde_json::json!({
        "config":{"id":"s","name":"s","strategy_name":"fixture","strategy_kind":"graph",
            "execution_provider":"ls","market_session":"J","dry_run":true,"allow_overnight":true,
            "stocks":[{"code":"000660"},{"code":"005930"},{"code":"035420"}],
            "builder_state":{"algorithm":{"graph":{"entryTrigger":"bar_close","nodes":[
                {"id":"trigger","kind":"trigger","data":{"trigger":"bar_close"}},
                {"id":"buy","kind":"action","data":{"action":"buy"}}],
                "edges":[{"source":"trigger","target":"buy"}]}}}},
        "stocks":[{"code":"000660"},{"code":"005930"},{"code":"035420"}]
    }))
    .unwrap();
    seed_fixture_workspace(
        &manager,
        empty_workspace("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN),
        job,
    )
    .await;
    let mut advanced_requests = 0;
    tokio::time::pause();
    for c in 0..3 {
        cycle_no.store(c, Ordering::SeqCst);
        let t = Utc::now().timestamp_millis();
        let evaluation = TEST_CANDLE_NOW.scope(
            now,
            manager.evaluate_job_once(
                state.clone(),
                "fixture",
                "prod",
                WATCH_BOT_WORKSPACE_KIND_DRY_RUN,
                "s",
            ),
        );
        tokio::pin!(evaluation);
        loop {
            tokio::select! {
                result = &mut evaluation => { result.unwrap(); break; }
                _ = tokio::task::yield_now() => {
                    let requests = log.lock().unwrap().len();
                    if requests > advanced_requests {
                        advanced_requests = requests;
                        tokio::time::advance(std::time::Duration::from_millis(1601)).await;
                    }
                }
            }
        }
        let snap = manager
            .workspace_snapshot("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN)
            .await;
        let reasons: Vec<_> = snap.jobs[0]
            .stocks
            .iter()
            .map(|r| format!("{}={:?}", r.code, r.last_signal_reason))
            .collect();
        eprintln!(
            "F4 B2 rotation cycle={c} ms={} reasons={reasons:?}",
            Utc::now().timestamp_millis() - t
        );
    }
    eprintln!("F4 B2 rotation requests={:?}", log.lock().unwrap());
    let seen = log.lock().unwrap().clone();
    for symbol in ["000660", "005930", "035420"] {
        assert!(
            seen.iter().any(|(_, s)| s == symbol),
            "never queried {symbol}: {seen:?}"
        );
    }
    assert_eq!(seen.iter().find(|(c, _)| *c == 1).unwrap().1, "035420");
    server.abort();
}

#[tokio::test]
async fn split_p3b_f4_b3_convergence_table() {
    const RELATIVE_TOLERANCE: f64 = 1e-6;
    let test_temp = crate::test_temp::TestTempDir::new("p3b-f4-convergence");
    let root = test_temp.path().to_path_buf();
    let state = crate::series_fetch::tests::n7f_test_state(&root, "http://127.0.0.1:0");
    let mut config: WatchBotJobConfig = serde_json::from_value(serde_json::json!({
        "id":"f4", "name":"f4", "strategy_name":"fixture", "signal_timeframe":"1m"
    }))
    .unwrap();
    for expression in ["ema(500)", "ema(1000)", "rsi(200)", "rsi(500)", "obv()"] {
        let runtime = ResolvedJobRuntime::Legacy {
        risk: Default::default(), position_sizing: None,
            entry: Some(
                crate::dsl::parse_condition(&format!("{expression} > 0"), crate::dsl::Logic::And)
                    .unwrap(),
            ),
            trading: None,
            exit: None,
        };
        let error = match runtime_minimum(&runtime, &config) {
            Ok(minimum) => fetch(
                &state,
                "005930",
                "self",
                "1m",
                "J",
                Utc::now(),
                minimum,
                None,
            )
            .await
            .unwrap_err(),
            Err(error) => error,
        };
        assert!(
            error.contains(if expression == "obv()" {
                "과거 봉 한도로 재현 불가"
            } else {
                "과거 봉 한도로 준비 불가"
            }),
            "{error}"
        );
        let signal = strategy::SignalResult {
            code: "005930".into(),
            name: "fixture".into(),
            action: strategy::Action::Buy,
            strength: 1.0,
            reason: "fixture".into(),
        };
        assert!(matches!(
            crate::watch_bot::freshness::entry_signal(signal, &Err(error.clone()), true).action,
            strategy::Action::Hold
        ));
        println!("F4 B3 {expression}: {error}; tolerance={RELATIVE_TOLERANCE:e}");
        config.signal_timeframe = "1d".into();
        assert!(runtime_minimum(&runtime, &config).unwrap() <= 1001);
        config.signal_timeframe = "1m".into();
    }
    // Positive control: the existing EMA200 parity fixture remains below the cap.
    assert!(minute_requirement("ema", &[200.0], 201, crate::c1_preparation::requirements::MinuteLine::Us, 1).unwrap() <= crate::history_cache::MAX_BARS);
}

#[test]
fn split_p3b2_sar_obv_stay_blocked_and_daily_periods_unchanged() {
    let mut config: WatchBotJobConfig = serde_json::from_value(serde_json::json!({
        "id":"p3b2", "name":"p3b2", "strategy_name":"fixture", "signal_timeframe":"1m"
    }))
    .unwrap();
    for (expression, name) in [("sar(0.02,0.02,0.2) > 0", "sar"), ("obv() > 0", "obv")] {
        let runtime = ResolvedJobRuntime::Legacy {
        risk: Default::default(), position_sizing: None,
            entry: Some(crate::dsl::parse_condition(expression, crate::dsl::Logic::And).unwrap()),
            trading: None,
            exit: None,
        };
        config.signal_timeframe = "1m".into();
        let error = runtime_minimum(&runtime, &config).unwrap_err();
        assert!(error.contains("과거 봉 한도로 재현 불가") && error.contains(name));
        let signal = strategy::SignalResult {
            code: "005930".into(),
            name: "fixture".into(),
            action: strategy::Action::Buy,
            strength: 1.0,
            reason: "fixture".into(),
        };
        assert!(matches!(
            super::super::freshness::entry_signal(signal, &Err(error.clone()), true).action,
            strategy::Action::Hold
        ));
        for timeframe in ["1d", "1w", "1mo"] {
            config.signal_timeframe = timeframe.into();
            assert_eq!(
                runtime_minimum(&runtime, &config).unwrap(),
                if name == "sar" { 3 } else { 2 }
            );
        }
        println!("SPLIT-P3B2 blocked {name}: {error}; D/W/M unchanged");
    }
}

// Four requested cases, using the pre-split full-input DSL/evaluator as oracle.
// The cache is exactly the newest MAX_BARS suffix, never a shortened toy window.
fn p3b2_checkpoint_case(pivot: bool, checkpoint_inside: bool) {
    let n = crate::history_cache::MAX_BARS + 20;
    let checkpoint = if checkpoint_inside { n - 4 } else { 2 };
    let mut full: Vec<_> = (0..n)
        .map(|i| {
            let close = 100.0 + i as f64;
            Candle::new(
                1_791_072_000 + i as i64 * 60,
                close,
                close + 1.0,
                close - 1.0,
                close,
                100.0,
            )
        })
        .collect();
    // A high pivot (2 left / 2 right) and a close reset; all subsequent moves rise.
    full[checkpoint].high = 10000.0;
    full[checkpoint].close = 50.0;
    full[checkpoint].low = 49.0;
    let cached = &full[n - crate::history_cache::MAX_BARS..];
    let expression = if pivot {
        "pivot_high(2,2) > 0"
    } else {
        "consecutive_up() > 0"
    };
    let condition = crate::dsl::parse_condition(expression, crate::dsl::Logic::And).unwrap();
    let runtime = ResolvedJobRuntime::Legacy {
        risk: Default::default(), position_sizing: None,
        entry: Some(condition.clone()),
        trading: None,
        exit: None,
    };
    let config: WatchBotJobConfig = serde_json::from_value(serde_json::json!({
        "id":"p3b2", "name":"p3b2", "strategy_name":"fixture", "signal_timeframe":"1m"
    }))
    .unwrap();
    assert!(runtime_minimum(&runtime, &config).unwrap() <= cached.len());
    let operand = &condition.exprs[0].left;
    let full_value = *crate::dsl::resolve_series(operand, &full).last().unwrap();
    let cached_value = *crate::dsl::resolve_series(operand, cached).last().unwrap();
    let health = legacy_input_health(&runtime, "1m", cached);
    let full_signal = strategy::evaluate_staged("005930", &full, Some(&condition), None, None, 0);
    assert!(matches!(full_signal.action, strategy::Action::Buy));
    if checkpoint_inside {
        health.as_ref().unwrap();
        assert_eq!(full_value, cached_value);
        let signal = strategy::evaluate_staged("005930", cached, Some(&condition), None, None, 0);
        assert!(matches!(
            super::super::freshness::entry_signal(signal, &health, true).action,
            strategy::Action::Buy
        ));
    } else {
        assert!(health
            .as_ref()
            .unwrap_err()
            .contains("과거 봉 한도로 재현 불가"));
        assert!(cached_value.is_nan() || full_value != cached_value);
        assert!(matches!(
            super::super::freshness::entry_signal(full_signal, &health, true).action,
            strategy::Action::Hold
        ));
    }
    // The graph path resolves the same indicator, including a historical read
    // at the first proven point (previous bar for pivot, two bars for the run).
    let offset = if pivot { 1 } else { 2 };
    let id = if pivot { "pivot" } else { "consecutive" };
    // P6 rejects ignored output names; consecutive selects direction via params
    // (default up) and exposes value. Keep the same checkpoint/cache assertions.
    let output = if pivot { "high" } else { "value" };
    let data = serde_json::json!({"indicator_id":id,"output":output,"alias":"checkpoint",
        "params":{"left_bars":2,"right_bars":2}})
    .as_object()
    .unwrap()
    .clone();
    let condition_data = serde_json::json!({"candle_reference":"closed_offset","candle_offset_bars":offset,
        "left_type":"indicator","left_indicator_alias":"checkpoint","operator":"greater_than","right_type":"value","right_value":0})
        .as_object().unwrap().clone();
    let plan = model::RuntimeGraphPlan {
        entrypoints: vec![],
        params: Default::default(),
        state_defaults: Default::default(),
        risk: Default::default(),
        position_sizing: None,
        nodes: [
            (
                "i".into(),
                model::RuntimeGraphNode {
                    id: "i".into(),
                    kind: "indicator".into(),
                    title: "i".into(),
                    data,
                },
            ),
            (
                "c".into(),
                model::RuntimeGraphNode {
                    id: "c".into(),
                    kind: "condition".into(),
                    title: "c".into(),
                    data: condition_data,
                },
            ),
        ]
        .into_iter()
        .collect(),
        incoming: Default::default(),
        outgoing: Default::default(),
    };
    let resolved = resolved_node_indicator(&plan.nodes["i"], &plan).unwrap();
    assert!(needs_checkpoint(&resolved.name));
    let graph_health = graph_input_health(
        &plan,
        "1m",
        &model::RuntimeSeriesRef::new("self", "1m"),
        cached,
        cached,
    );
    assert_eq!(graph_health.is_ok(), checkpoint_inside, "{graph_health:?}");
    println!("SPLIT-P3B2 {expression}: full={} cache={} checkpoint_inside={checkpoint_inside} values={full_value}/{cached_value} legacy={health:?} graph_offset={offset} graph={graph_health:?}", full.len(), cached.len());
}

#[test]
fn split_p3b2_consecutive_reset_inside_allows_same_value_and_buy() {
    p3b2_checkpoint_case(false, true);
}

#[test]
fn split_p3b2_consecutive_unbroken_cache_blocks() {
    p3b2_checkpoint_case(false, false);
}

#[test]
fn split_p3b2_confirmed_pivot_inside_allows_same_value_and_buy() {
    p3b2_checkpoint_case(true, true);
}

#[test]
fn split_p3b2_last_pivot_outside_cache_blocks() {
    p3b2_checkpoint_case(true, false);
}

#[test]
fn spl_s7c_f1_auxiliary_closed_offset_requires_earlier_checkpoint() {
    let aux: Vec<_> = [(0, 1.0), (900, 2.0), (1800, 3.0), (2700, 2.0)]
        .into_iter()
        .map(|(ts, close)| Candle::new(ts, close, close, close, close, 1.0))
        .collect();
    let base: Vec<_> = [3600, 3900, 4200]
        .into_iter()
        .map(|ts| Candle::new(ts, 1.0, 1.0, 1.0, 1.0, 1.0))
        .collect();
    let plan = model::RuntimeGraphPlan {
        entrypoints: vec![],
        params: Default::default(),
        state_defaults: Default::default(),
        risk: Default::default(),
        position_sizing: None,
        nodes: [
            ("i", "indicator", serde_json::json!({
                "indicator_id":"consecutive", "output":"value", "alias":"checkpoint",
                "series_target":"self", "series_timeframe":"15m"
            })),
            ("c", "condition", serde_json::json!({
                "series_target":"self", "series_timeframe":"15m",
                "candle_reference":"closed_offset", "candle_offset_bars":1,
                "left_type":"indicator", "left_indicator_alias":"checkpoint",
                "operator":"greater_than", "right_type":"value", "right_value":0
            })),
        ]
        .into_iter()
        .map(|(id, kind, data)| (id.into(), model::RuntimeGraphNode {
            id: id.into(), kind: kind.into(), title: id.into(),
            data: data.as_object().unwrap().clone(),
        }))
        .collect(),
        incoming: Default::default(),
        outgoing: Default::default(),
    };
    // Offset 1 reads auxiliary index 2; the only reset is later, at index 3.
    let health = graph_input_health(
        &plan, "5m", &model::RuntimeSeriesRef::new("self", "15m"), &base, &aux,
    );
    assert!(health.is_err(), "later reset must not certify index 2: {health:?}");
}

#[tokio::test]
async fn sw_p17_daily_context_actual_count_warmup_and_session_close() {
    let test_temp = crate::test_temp::TestTempDir::new("sw-p17-daily-context");
    let root = test_temp.path().to_path_buf();
    let date = NaiveDate::from_ymd_opt(2026, 10, 2).unwrap();
    crate::wts_calendar::write_fixture(&root, vec![
        crate::candle_expectations::tests::ordinary("kr", "krx", date),
        crate::candle_expectations::tests::ordinary("us", "regular", date),
    ]);
    let state = crate::series_fetch::tests::n7f_test_state(&root, "http://127.0.0.1:1");
    let plan = model::build_plan_from_builder_state(&serde_json::json!({
        "algorithm":{"graph":{"nodes":[{"id":"average", "kind":"indicator", "title":"평균",
        "data":{"indicator_id":"sma","params":{"period":241}}}]}}
    }), &std::collections::BTreeMap::new()).unwrap().unwrap();
    let last = date.and_hms_opt(0, 0, 0).unwrap().and_utc().timestamp();
    let bars: Vec<_> = (0..265).map(|i| Candle::new(last - (264-i)*86400, 10.0, 10.0, 10.0, 10.0, 1.0)).collect();
    let run = |plan, candles, now| context(&state, series::RuntimeSeriesContextRequest {
        plan, symbol: "005930", base_timeframe: "1d", base_candles: candles,
        market_session: Some("J"), feed_batch: None, now,
        us_daily_signal_timing: Default::default(), base_clocks: None,
    }, None, None);
    let closed = "2026-10-02T21:00:00Z".parse().unwrap(); // next calendar day KST06:00, exact non-calendar boundary
    run(&plan, &bars, closed).await.unwrap();
    let error = run(&plan, &bars[25..], closed).await.unwrap_err();
    assert_eq!(error, "봉 부족(확보 240봉)");
    assert_eq!(run(&plan, &[], closed).await.unwrap_err(), "봉 부족(확보 0봉)");
    // Same request is rechecked on retry; no previous success authorizes a short input.
    run(&plan, &bars[24..], closed).await.unwrap();
    let forming = "2026-10-02T01:00:00Z".parse().unwrap();
    assert_eq!(run(&plan, &bars[24..], forming).await.unwrap_err(), "봉 부족(확보 240봉)");
    assert_eq!(run(&plan, &bars[24..], "2026-10-02T20:59:59Z".parse().unwrap()).await.unwrap_err(), "봉 부족(확보 240봉)");
    // US D uses the official regular venue even when the selected session is after.
    let clocks: crate::watch_bot::order_candle_guard::RowClocks = bars
        .iter()
        .map(|bar| (bar.ts, (bar.ts + 10 * 86_400) * 1000))
        .collect();
    assert_eq!(closed_daily_prefix_len(
        "after", "2026-10-03T01:00:00Z".parse().unwrap(), &bars, Some(&clocks),
        crate::history_cache::UsDailySignalTiming::AtMarketClose,
    ).unwrap(), 265);
    assert_eq!(closed_daily_prefix_len(
        "after", "2026-10-03T01:00:00Z".parse().unwrap(), &bars, Some(&clocks), Default::default()
    ).unwrap(), 264, "after_settlement waits for Monday 09:30 ET");
    assert_eq!(closed_daily_prefix_len(
        "regular", "2026-10-02T15:00:00Z".parse().unwrap(), &bars, Some(&clocks), Default::default()
    ).unwrap(), 264);
    let mut no_ma = plan.clone();
    no_ma.nodes.clear();
    run(&no_ma, &[], closed).await.unwrap(); // D38 must not add an MA gate to event-only graphs.
    let mut warmup = plan.clone();
    warmup.nodes.get_mut("average").unwrap().data.insert("indicator_id".into(), "dema".into());
    assert!(graph_minimum(&warmup, "1d", "self", "1d").unwrap() > 265);
    assert_eq!(run(&warmup, &bars, closed).await.unwrap_err(), "봉 부족(확보 265봉)");
    drop(state);
}

#[tokio::test]
async fn degate_current_period_stays_forming_for_history_consumer() {
    let _guard=crate::history_cache::lock_owner_tests();
    let test_temp = crate::test_temp::TestTempDir::new("w4b-forming");
    let root = test_temp.path().to_path_buf();
    let app=axum::Router::new().route("/internal/candle-ingestion/history-cache/:symbol",axum::routing::get(|axum::extract::Query(q):axum::extract::Query<HashMap<String,String>>|async move {
        let rows=vec![serde_json::json!({"stck_bsop_date":"20261002",
            "stck_oprc":200,"stck_hgpr":200,"stck_lwpr":200,"stck_clpr":200,"acml_vol":5}),
            serde_json::json!({"stck_bsop_date":"20261001","stck_oprc":100,"stck_hgpr":100,"stck_lwpr":100,"stck_clpr":100,"acml_vol":4})];
        let rows=rows.into_iter().filter(|r|{let d=r["stck_bsop_date"].as_str().unwrap();q["from"].as_str()<=d && d<=q["to"].as_str()}).collect::<Vec<_>>();
        axum::Json(serde_json::json!({"rt_cd":"0","output2":rows}))
    }));
    let listener=tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url=format!("http://{}",listener.local_addr().unwrap());
    let server=tokio::spawn(async move{axum::serve(listener,app).await.unwrap();});
    let state=crate::series_fetch::tests::n7f_test_state(&root,&url);
    let before="2026-10-02T20:59:59Z".parse().unwrap();
    let previous=Candle::new("2026-10-01T00:00:00Z".parse::<chrono::DateTime<Utc>>().unwrap().timestamp(),100.0,100.0,100.0,100.0,4.0);
    assert_eq!(healthy_candles(&state,"005930","self","1d","J",before,1,None).await.unwrap(),vec![previous]);
    let closed=healthy_candles(&state,"005930","self","1d","J","2026-10-02T21:00:00Z".parse().unwrap(),1,None).await.unwrap();
    assert_eq!(closed,vec![previous,Candle::new("2026-10-02T00:00:00Z".parse::<chrono::DateTime<Utc>>().unwrap().timestamp(),200.0,200.0,200.0,200.0,5.0)]);
    server.abort();let _=server.await;
}

// ── L2 WTS #72 (P1-CACHE-PROOF) regressions ────────────────────────────────

fn l2_72_weekdays_ending(end: NaiveDate, count: usize) -> Vec<NaiveDate> {
    let mut days = Vec::new();
    let mut date = end;
    while days.len() < count {
        if date.weekday().num_days_from_monday() < 5 {
            days.push(date);
        }
        date -= chrono::Duration::days(1);
    }
    days.reverse();
    days
}

fn l2_72_daily_rows(days: &[NaiveDate], closes: &[f64]) -> Vec<serde_json::Value> {
    days.iter()
        .zip(closes)
        .map(|(date, close)| {
            serde_json::json!({
                "stck_bsop_date": date.format("%Y%m%d").to_string(),
                "stck_oprc": close, "stck_hgpr": close, "stck_lwpr": close, "stck_clpr": close,
                "acml_vol": 100,
            })
        })
        .collect()
}

fn l2_72_closes(base: f64, returns: &[f64]) -> Vec<f64> {
    let mut closes = vec![base];
    for value in returns {
        closes.push(closes.last().copied().unwrap_or(base) * value.exp());
    }
    closes
}

#[tokio::test]
async fn l2_72_entry_health_requires_verified_proof() {
    let _guard = crate::history_cache::lock_owner_tests();
    let test_temp = crate::test_temp::TestTempDir::new("l2-72-verified");
    let root = test_temp.path().to_path_buf();
    let app = axum::Router::new().route(
        "/internal/candle-ingestion/history-cache/:symbol",
        axum::routing::get(|axum::extract::Query(q): axum::extract::Query<HashMap<String, String>>| async move {
            let from = q.get("from").cloned().unwrap_or_default();
            let to = q.get("to").cloned().unwrap_or_default();
            let rows = vec![
                serde_json::json!({"stck_bsop_date":"20261002","stck_oprc":200,"stck_hgpr":200,"stck_lwpr":200,"stck_clpr":200,"acml_vol":5}),
                serde_json::json!({"stck_bsop_date":"20261001","stck_oprc":100,"stck_hgpr":100,"stck_lwpr":100,"stck_clpr":100,"acml_vol":4}),
            ];
            let rows = rows
                .into_iter()
                .filter(|row| {
                    let date = row["stck_bsop_date"].as_str().unwrap();
                    from.as_str() <= date && date <= to.as_str()
                })
                .collect::<Vec<_>>();
            axum::Json(serde_json::json!({"rt_cd":"0","output2":rows}))
        }),
    );
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let state = crate::series_fetch::tests::n7f_test_state(&root, &url);
    let now = "2026-10-02T21:00:00Z".parse().unwrap();
    let mut response = fetch(&state, "005930", "self", "1d", "J", now, 1, None)
        .await
        .unwrap();
    entry_health(&response).unwrap();
    assert!(response.verified, "healthy fetch must carry the completion proof");
    response.verified = false;
    assert_eq!(entry_health(&response).unwrap_err(), "과거 봉 확인 안 됨");
    server.abort();
}

struct L2CorrelationOutcome {
    action: String,
    fills: usize,
    message: Option<String>,
    planted_untouched: bool,
    cache_entries: usize,
}

async fn l2_72_correlation_cycle(
    forming: bool,
    held_history_fails: bool,
    plant_held_cache: bool,
) -> L2CorrelationOutcome {
    let _guard = crate::history_cache::lock_owner_tests();
    let test_temp = crate::test_temp::TestTempDir::new("l2-72-correlation");
    let root = test_temp.path().to_path_buf();
    let now: chrono::DateTime<Utc> = "2026-10-02T01:00:00Z".parse().unwrap();
    let today = now.with_timezone(&crate::util::kst_offset()).date_naive();
    let mut entries = Vec::new();
    let mut date = today - chrono::Duration::days(400);
    while date <= today {
        entries.push(if date.weekday().num_days_from_monday() < 5 {
            crate::candle_expectations::tests::ordinary("kr", "krx", date)
        } else {
            crate::candle_expectations::tests::entry(
                "kr",
                "krx",
                date,
                crate::candle_expectations::CalendarState::ConfirmedClosed,
            )
        });
        date = date.succ_opt().unwrap();
    }
    crate::wts_calendar::write_fixture(&root, entries.clone());
    std::fs::create_dir_all(root.join("shared/market-calendar")).unwrap();
    std::fs::write(
        root.join("shared/market-calendar/market-ledger.json"),
        serde_json::to_vec(&serde_json::json!({"schema_version":2,"generated_at":now.to_rfc3339(),"entries":entries})).unwrap(),
    ).unwrap();

    let days = l2_72_weekdays_ending(today, 10);
    let candidate = l2_72_closes(200.0, &[0.0, 0.0, 0.0, 0.02, 0.01, -0.01, 0.01, -0.01, 0.0]);
    let held = l2_72_closes(100.0, &[0.0, 0.0, 0.0, -0.02, 0.01, -0.01, 0.01, -0.01, 0.0]);
    let other = l2_72_closes(90.0, &[0.0; 9]);
    let mut series = HashMap::new();
    series.insert("000660".to_string(), l2_72_daily_rows(&days, &candidate));
    series.insert("005930".to_string(), l2_72_daily_rows(&days, &held));
    series.insert("035420".to_string(), l2_72_daily_rows(&days, &other));
    let quotes = serde_json::json!({"quotes": [
        {"code": "000660", "price": candidate[9], "recv_ts": Utc::now().timestamp_millis()},
        {"code": "005930", "price": held[9], "recv_ts": Utc::now().timestamp_millis()},
        {"code": "035420", "price": other[9], "recv_ts": Utc::now().timestamp_millis()}
    ]});
    let app = axum::Router::new().fallback({
        let series = series.clone();
        let quotes = quotes.clone();
        move |request: axum::extract::Request| {
            let series = series.clone();
            let quotes = quotes.clone();
            async move {
                let path = request.uri().path();
                if path == "/api/markets/realtime/prices" {
                    return axum::Json(quotes);
                }
                if path.contains("/history-cache/") {
                    let symbol = path.rsplit('/').next().unwrap_or_default();
                    if held_history_fails && symbol == "005930" {
                        return axum::Json(serde_json::json!({"rt_cd": "1"}));
                    }
                    let query = request.uri().query().unwrap_or("");
                    let (mut from, mut to) = ("", "");
                    for part in query.split('&') {
                        if let Some(value) = part.strip_prefix("from=") {
                            from = value;
                        }
                        if let Some(value) = part.strip_prefix("to=") {
                            to = value;
                        }
                    }
                    let rows = series
                        .get(symbol)
                        .map(|rows| {
                            rows.iter()
                                .filter(|row| {
                                    let date = row["stck_bsop_date"].as_str().unwrap();
                                    from <= date && date <= to
                                })
                                .cloned()
                                .collect::<Vec<_>>()
                        })
                        .unwrap_or_default();
                    return axum::Json(serde_json::json!({"rt_cd": "0", "output2": rows}));
                }
                axum::Json(serde_json::json!({}))
            }
        }
    });
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let state = Arc::new(crate::series_fetch::tests::n7f_test_state(&root, &url));
    let manager = state.watch_bot.clone();
    let mut nodes = vec![
        serde_json::json!({"id": "trigger", "kind": "trigger", "data": {"trigger": "bar_close"}}),
        serde_json::json!({"id": "buy", "kind": "action", "data": {"action": "buy"}}),
    ];
    if forming {
        // Detached forming condition: it marks the primary axis as forming
        // without changing the unconditional buy wiring under test.
        nodes.push(serde_json::json!({"id": "probe", "kind": "condition", "data": {
            "mode": "expression", "expression": "1 > 0", "candle_reference": "forming"
        }}));
    }
    let job: WatchBotPersistedJob = serde_json::from_value(serde_json::json!({
        "config": {
            "id": "l2-72", "name": "l2-72", "strategy_name": "l2-72", "strategy_kind": "graph",
            "execution_provider": "ls", "market_session": "J", "signal_timeframe": "1d",
            "dry_run": true, "allow_overnight": true,
            "commission_rate_pct": 0.0, "tax_rate_pct": 0.0, "slippage_rate_pct": 0.0,
            "risk_policy": {"max_pair_correlation": 0.8, "correlation_lookback_bars": 5},
            "stocks": [{"code": "000660"}, {"code": "005930"}, {"code": "035420"}],
            "builder_state": {"algorithm": {"graph": {
                "entryTrigger": "bar_close",
                "nodes": nodes,
                "edges": [{"source": "trigger", "target": "buy"}]
            }}}
        },
        "stocks": [
            {"code": "000660"},
            {"code": "005930", "strategy_qty": 10, "strategy_avg_entry_price": 100.0,
             "strategy_market_value": 100000, "strategy_cost_amount": 100000},
            {"code": "035420"}
        ]
    }))
    .unwrap();
    let held_key = crate::series_fetch::session_candle_cache_key("J", "005930", "1d");
    let planted = vec![
        Candle::new(1, 1.0, 1.0, 1.0, 1.0, 1.0),
        Candle::new(60, 2.0, 2.0, 2.0, 2.0, 1.0),
        Candle::new(120, 3.0, 3.0, 3.0, 3.0, 1.0),
    ];
    if plant_held_cache {
        state.candles.put(&held_key, planted.clone()).unwrap();
    }
    seed_fixture_workspace(
        &manager,
        empty_workspace("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN),
        job,
    )
    .await;
    TEST_CANDLE_NOW
        .scope(
            now,
            manager.evaluate_job_once(
                state.clone(),
                "fixture",
                "prod",
                WATCH_BOT_WORKSPACE_KIND_DRY_RUN,
                "l2-72",
            ),
        )
        .await
        .unwrap();
    let snapshot = manager
        .workspace_snapshot("fixture", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN)
        .await;
    let job = &snapshot.jobs[0];
    let row = job.stocks.iter().find(|row| row.code == "000660").unwrap();
    let fills = job
        .fills
        .iter()
        .filter(|fill| fill.stock_code == "000660" && fill.side == "BUY")
        .count();
    let cache_entries = state.candles.index_entries();
    let planted_untouched = match state.candles.get(&held_key) {
        Some(candles) => &*candles == planted.as_slice(),
        None => !plant_held_cache,
    };
    server.abort();
    L2CorrelationOutcome {
        action: row.last_signal_action.clone().unwrap_or_default(),
        fills,
        message: row.last_order_message.clone(),
        planted_untouched,
        cache_entries,
    }
}

#[tokio::test]
async fn l2_72_held_correlation_uses_history_proof_not_shared_cache() {
    let healthy = l2_72_correlation_cycle(false, false, false).await;
    assert_eq!(healthy.action, "BUY", "{:?}", healthy.message);
    assert_eq!(healthy.fills, 1, "healthy held history must allow the dry-run BUY");
    assert_eq!(healthy.cache_entries, 0, "evaluation must not write the old shared cache");
    let failed = l2_72_correlation_cycle(false, true, true).await;
    assert_eq!(failed.action, "BUY", "the raw signal is still BUY");
    assert_eq!(failed.fills, 0, "held history failure must block the candidate BUY");
    assert!(
        failed.message.as_deref().is_some_and(|message| message.contains("과거 봉 확인 안 됨")),
        "block reason must name the held history failure: {:?}",
        failed.message
    );
    assert!(failed.planted_untouched, "planted shared-cache prefix must not be consumed or overwritten");
}

#[tokio::test]
async fn l2_72_forming_bar_is_excluded_from_held_correlation() {
    // Closed-prefix correlation is 0.105; including the forming bar shifts the
    // window to a 1.000 correlation against the held series.
    let outcome = l2_72_correlation_cycle(true, false, false).await;
    assert_eq!(outcome.action, "BUY");
    assert_eq!(outcome.fills, 1, "closed-prefix correlation must pass: {:?}", outcome.message);
    assert!(
        outcome.message.as_deref().is_none_or(|message| !message.contains("상관")),
        "correlation must not block: {:?}",
        outcome.message
    );
}

#[tokio::test]
async fn l2_72_healthy_candles_us_daily_waits_for_settlement_receipt() {
    use crate::history_cache::UsDailySignalTiming;
    let test_temp = crate::test_temp::TestTempDir::new("l2-72-us-settle");
    let root = test_temp.path().to_path_buf();
    let mut entries = Vec::new();
    for date in ["2026-12-01", "2026-12-02", "2026-12-03", "2026-12-04", "2026-12-07", "2026-12-08", "2026-12-09"] {
        let date = NaiveDate::parse_from_str(date, "%Y-%m-%d").unwrap();
        entries.push(crate::candle_expectations::tests::ordinary("us", "regular", date));
    }
    crate::wts_calendar::write_fixture(&root, entries);
    let master = crate::us_master::catalog_path(root.to_str().unwrap());
    std::fs::create_dir_all(master.parent().unwrap()).unwrap();
    std::fs::write(
        master,
        serde_json::to_vec(&serde_json::json!({
            "synced_at":"2026-12-01T00:00:00Z", "sources":[],
            "counts":{"total":1,"eligible":1,"excluded":0,"by_exchange":{},"by_security_type":{},"by_exclude_reason":{},"eligible_by_exchcd":{}},
            "symbols":[{"symbol":"AAPL","raw_symbol":"AAPL","exchange":"NAS","exchange_id":"22",
                "exchange_name":"NASDAQ","name_ko":"fixture","name_en":"fixture","security_type":"2",
                "currency":"USD","industry_code":"","tick_size_type":"","classification":"",
                "exchcd":"82","eligible":true}]
        })).unwrap(),
    ).unwrap();
    let key = coordinate(root.to_str().unwrap(), "AAPL", "self", "1d", "regular").unwrap();
    let id = crate::calendar_contract::hash(&serde_json::to_vec(&key).unwrap());
    let fri = "2026-12-04T00:00:00Z".parse::<chrono::DateTime<Utc>>().unwrap().timestamp();
    let mon = "2026-12-07T00:00:00Z".parse::<chrono::DateTime<Utc>>().unwrap().timestamp();
    std::fs::create_dir_all(root.join("history-cache")).unwrap();
    std::fs::write(
        root.join("history-cache").join(format!("{id}.json")),
        serde_json::to_vec(&serde_json::json!({
            "key": key,
            "bars": [
                {"ts": fri, "open": 100.0, "high": 101.0, "low": 99.0, "close": 100.0, "volume": 10.0},
                {"ts": mon, "open": 101.0, "high": 102.0, "low": 100.0, "close": 101.0, "volume": 1.0}
            ],
            "covered_from": "2025-01-01",
            "first_supplied_ts": fri,
            "krx_finality_version": 0,
            "received_at": {
                fri.to_string(): "2026-12-07T14:31:00Z",
                mon.to_string(): "2026-12-07T21:05:00Z"
            }
        })).unwrap(),
    ).unwrap();
    let app = axum::Router::new().route(
        "/v2/execute",
        axum::routing::post(|axum::Json(_): axum::Json<serde_json::Value>| async move {
            axum::Json(serde_json::json!({
                "status": 200, "headers": {"tr_cont": "N"}, "attempts": 1,
                "result": "success", "outcome_unknown": false,
                "payload": {"rsp_cd": "00000",
                    "g3204OutBlock": {"cts_date": "", "s_time": "093000", "e_time": "160000", "timediff": "-14"},
                    "g3204OutBlock1": [
                        {"date": "20261204", "open": 100, "high": 101, "low": 99, "close": 100, "volume": 10}
                    ]}
            }))
        }),
    );
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let mut state = crate::series_fetch::tests::n7f_test_state(&root, &url);
    state.ls_auth = Some(crate::ls_rest::LsAuth::test_fixture_at(&url));
    let now = "2026-12-08T01:30:00Z".parse().unwrap(); // Mon 20:30 ET
    let after = healthy_candles_with_timing(
        &state, "AAPL", "self", "1d", "regular", now, 2, None,
        UsDailySignalTiming::AfterSettlement,
    ).await;
    assert_eq!(after.unwrap_err(), "봉 부족(확보 1봉)");
    let close = healthy_candles_with_timing(
        &state, "AAPL", "self", "1d", "regular", now, 2, None,
        UsDailySignalTiming::AtMarketClose,
    ).await.unwrap();
    assert_eq!(close.len(), 2, "at_market_close keeps the ET 16:00 row");
    server.abort();
}

#[test]
fn degate_us_week_and_month_visibility_keeps_et_close_and_provider_labels() {
    let epoch=|s:&str|s.parse::<chrono::DateTime<Utc>>().unwrap().timestamp();
    let week=Candle::new(epoch("2026-03-02T00:00:00Z"),111.0,111.0,111.0,111.0,1.0);
    let month=Candle::new(epoch("2026-11-01T00:00:00Z"),222.0,222.0,222.0,222.0,2.0);
    let original=model::RuntimeSeriesContext{base_timeframe:"1m".into(),series:HashMap::from([
        (model::RuntimeSeriesRef::new("spx","1w"),vec![week]),
        (model::RuntimeSeriesRef::new("comp","1mo"),vec![month]),
    ]),..Default::default()};
    let plan=model::RuntimeGraphPlan{entrypoints:vec![],params:Default::default(),state_defaults:Default::default(),risk:Default::default(),position_sizing:None,nodes:Default::default(),incoming:Default::default(),outgoing:Default::default()};
    let (_,visible)=preview_visibility("/nonexistent-w4b-calendar","005930","J","2026-12-01T00:00:00Z".parse().unwrap(),&plan,&[],&original,Default::default()).unwrap();
    let w=&visible.series[&model::RuntimeSeriesRef::new("spx","1w")][0];
    let m=&visible.series[&model::RuntimeSeriesRef::new("comp","1mo")][0];
    assert_eq!(*w,Candle{ts:epoch("2026-03-08T20:00:00Z"),..week});
    assert_eq!(*m,Candle{ts:epoch("2026-11-30T21:00:00Z"),..month});
    assert_eq!(original.series[&model::RuntimeSeriesRef::new("spx","1w")],vec![week]);
    assert_eq!(original.series[&model::RuntimeSeriesRef::new("comp","1mo")],vec![month]);
}
