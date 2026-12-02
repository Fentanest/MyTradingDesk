//! SPLIT-P3K4: execute endpoint, synthetic history transport only; no orders.
use super::*;
use chrono::{Datelike, NaiveDate};
use std::sync::Mutex;

fn indicator_request(indicator: &str, period: usize, timeframe: &str) -> ExecuteRequest {
    serde_json::from_value(json!({
        "stocks":["005930"], "market_session":"J", "signal_timeframe":timeframe,
        "builder_state":{"algorithm":{"graph":{
            "entryTrigger":"bar_close", "nodes":[
                {"id":"trigger","kind":"trigger","data":{"trigger":"bar_close"}},
                {"id":"average","kind":"indicator","data":{"indicator_id":indicator,"alias":"avg","params":{"period":period}}},
                {"id":"condition","kind":"condition","data":{"mode":"expression","expression":"close > avg"}},
                {"id":"buy","kind":"action","data":{"action":"buy"}}
            ], "edges":[
                {"source":"trigger","target":"condition"},
                {"source":"condition","target":"buy","branch":"true"}
            ]
        }}}
    })).unwrap()
}

fn graph_request() -> ExecuteRequest {
    serde_json::from_value(json!({
        "stocks":["005930"], "market_session":"J", "signal_timeframe":"1d",
        "builder_state":{"algorithm":{"graph":{
            "entryTrigger":"bar_close", "nodes":[
                {"id":"trigger","kind":"trigger","data":{"trigger":"bar_close"}},
                {"id":"buy","kind":"action","data":{"action":"buy"}},
                {"id":"aux","kind":"indicator","data":{"indicator_id":"sma", "params":{"period":5}, "series_target":"kospi200","series_timeframe":"1d"}},
                {"id":"beta","kind":"indicator","data":{"indicator_id":"beta", "benchmark_target":"kospi", "params":{"period":2}}}
            ], "edges":[{"source":"trigger","target":"buy"}]
        }}}
    })).unwrap()
}

async fn preview_without_store(
    state: Arc<EngineState>,
    req: ExecuteRequest,
    now: chrono::DateTime<chrono::Utc>,
) -> Value {
    let response = execute_strategy_at(state, req, now).await.0;
    assert_eq!(response["status"], "success", "{response}");
    response
}

#[tokio::test]
async fn split_p3k4_execute_all_series_zero_store_parity_and_recovery() {
    // A zero-byte read can still be a missing-file store attempt. Pin the
    // consumer boundary as well as the runtime I/O counters below.
    let preview_source = include_str!("main.rs")
        .split_once("async fn execute_strategy(")
        .unwrap()
        .1
        .split_once("fn resolve_execute_runtime(")
        .unwrap()
        .0;
    for source in [preview_source, include_str!("watch_bot/history.rs")] {
        for forbidden in [
            "candle_store::",
            "historical_reader::",
            "candle_csv::",
            "candle_wal::",
            "benchmark_store::",
            "fetch_candles_for_session",
            "build_runtime_series_context_for_symbol",
            "freshness::load_engine",
        ] {
            // Comments may document the former path; only executable lines count.
            assert!(
                !source
                    .lines()
                    .filter(|line| !line.trim_start().starts_with("//"))
                    .any(|line| line.contains(forbidden)),
                "historical store path: {forbidden}"
            );
        }
    }
    let _guard = history_cache::lock_owner_tests();
    let now = "2026-10-03T00:00:00Z"
        .parse::<chrono::DateTime<chrono::Utc>>()
        .unwrap();
    let root = std::env::temp_dir().join(format!(
        "split-p3k4-{}",
        std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .unwrap()
            .as_nanos()
    ));
    let path = root.join("candle-store/krx/D/005930.csv");
    std::fs::create_dir_all(path.parent().unwrap()).unwrap();
    std::fs::write(
        &path,
        include_str!("../tests/fixtures/split-p3b/store-daily.csv"),
    )
    .unwrap();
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
            candle_expectations::tests::ordinary("kr", "krx", date)
        } else {
            candle_expectations::tests::entry(
                "kr",
                "krx",
                date,
                candle_expectations::CalendarState::ConfirmedClosed,
            )
        });
        date = date.succ_opt().unwrap();
    }
    // Legacy baseline alone uses the legacy calendar and stored fixture.
    std::fs::create_dir_all(root.join("shared/market-calendar")).unwrap();
    std::fs::write(
        root.join("shared/market-calendar/market-ledger.json"),
        serde_json::to_vec(&json!({
            "schema_version":2,"generated_at":now.to_rfc3339(),"entries":entries
        }))
        .unwrap(),
    )
    .unwrap();
    // Exercise pre-calendar warmup: cache validates only from 2026 onward.
    wts_calendar::write_fixture(
        &root,
        entries
            .iter()
            .filter(|e| e.date.starts_with("2026"))
            .cloned()
            .collect(),
    );
    std::fs::create_dir_all(root.join("shared/catalog/kr")).unwrap();
    std::fs::write(
        root.join("shared/catalog/kr/symbols.json"),
        r#"[{"code":"005930","name":"005930","market":"KOSPI"}]"#,
    )
    .unwrap();
    let failed = Arc::new(Mutex::new(String::new()));
    let calls = Arc::new(Mutex::new(Vec::<(String, String)>::new()));
    let provider_bars = Arc::new(Mutex::new(bars.clone()));
    let app = axum::Router::new().route("/internal/candle-ingestion/history-cache/:symbol", axum::routing::get({
        let bars = provider_bars.clone(); let failed = failed.clone(); let calls = calls.clone();
        move |Path(symbol): Path<String>, axum::extract::Query(q): axum::extract::Query<HashMap<String,String>>| {
            let bars = bars.clone(); let failed = failed.clone(); let calls = calls.clone();
            async move {
                calls.lock().unwrap().push((symbol.clone(), q["from"].clone()));
                assert_eq!(q["axis"], "J"); assert_eq!(q["period"], "D");
                if *failed.lock().unwrap() == symbol {
                    return (axum::http::StatusCode::SERVICE_UNAVAILABLE, Json(json!({})));
                }
                let from = NaiveDate::parse_from_str(&q["from"], "%Y%m%d").unwrap();
                let to = NaiveDate::parse_from_str(&q["to"], "%Y%m%d").unwrap();
                let rows: Vec<_> = bars.lock().unwrap().iter().filter_map(|c| {
                    let d = chrono::DateTime::from_timestamp(c.ts,0).unwrap().date_naive();
                    if d < from || d > to { return None; }
                    Some(json!({"stck_bsop_date":d.format("%Y%m%d").to_string(),
                        "stck_oprc":c.open,"stck_hgpr":c.high,"stck_lwpr":c.low,"stck_clpr":c.close,"acml_vol":c.volume,
                        "bstp_nmix_oprc":c.open,"bstp_nmix_hgpr":c.high,"bstp_nmix_lwpr":c.low,"bstp_nmix_prpr":c.close}))
                }).collect();
                (axum::http::StatusCode::OK, Json(json!({"rt_cd":"0","output2":rows})))
            }
        }
    }));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move {
        axum::serve(listener, app).await.unwrap();
    });
    let state = series_fetch::tests::n7f_test_state(&root, &url);
    let baseline = bars.clone();
    let req = indicator_request("sma", 20, "1d");
    let ResolvedExecuteRuntime::Graph(plan) = resolve_execute_runtime(&state, &req).unwrap() else {
        panic!("graph runtime required")
    };
    let old = graph_runtime::replay::replay_execute_preview_with_context(
        &plan, "005930", &baseline, None,
    )
    .unwrap();
    assert!(
        old.simulated_orders > 0,
        "baseline must exercise the indicator / action"
    );
    let expected = strategy::SignalResult {
        code: "005930".into(),
        name: "005930".into(),
        strength: match old.action {
            strategy::Action::Buy => 1.0,
            strategy::Action::Sell => -1.0,
            strategy::Action::Hold => 0.0,
        },
        action: old.action,
        reason: old.reason,
    };
    let state = Arc::new(state);
    let actual = preview_without_store(state.clone(), req, now).await;
    assert_eq!(
        actual["results"][0],
        serde_json::to_value(&expected).unwrap()
    );
    assert!((actual["results"][0]["strength"].as_f64().unwrap() - expected.strength).abs() <= 1e-6);
    assert_eq!(
        calls
            .lock()
            .unwrap()
            .iter()
            .min_by_key(|(_, from)| from)
            .unwrap()
            .clone(),
        (
            "005930".into(),
            (now.date_naive() - chrono::Duration::days(400))
                .format("%Y%m%d")
                .to_string()
        )
    );
    // A corrupt store and misleading old memory entries cannot affect recovery.
    std::fs::write(&path, "corrupt,store\n").unwrap();
    for key in [
        series_fetch::session_candle_cache_key("J", "005930", "1d"),
        format!(
            "preview-raw::{}",
            series_fetch::session_candle_cache_key("J", "005930", "1d")
        ),
    ] {
        state.candles.put(&key, bars.clone()).unwrap();
    }
    // Calendar coverage cannot change base/auxiliary/benchmark evaluation.
    let unknown = preview_without_store(state.clone(), graph_request(), now).await;
    assert_eq!(unknown["results"][0]["action"], "BUY", "{unknown}");
    assert_eq!(unknown["warnings"], json!([]), "{unknown}");
    wts_calendar::write_fixture(&root, entries);
    let graph = preview_without_store(state.clone(), graph_request(), now).await;
    assert!(graph["warnings"].as_array().unwrap().is_empty(), "{graph}");
    assert_eq!(unknown["results"], graph["results"]);
    for symbol in ["005930", "2001", "0001"] {
        assert!(calls.lock().unwrap().iter().any(|(s, _)| s == symbol));
        *failed.lock().unwrap() = symbol.into();
        let blocked = preview_without_store(state.clone(), graph_request(), now).await;
        assert_eq!(blocked["results"][0]["action"], "HOLD", "{blocked}");
        assert!(
            blocked["warnings"].to_string().contains("과거 봉 확인 안 됨"),
            "{blocked}"
        );
    }
    failed.lock().unwrap().clear();
    let recovered = preview_without_store(state.clone(), graph_request(), now).await;
    assert_eq!(graph["results"], recovered["results"]);
    // Invalid daily periods are rejected before history/cache reads; valid
    // periods are checked against the bars actually returned by history.
    let admission = preview_source.split_once("let symbol_names =").unwrap().0;
    assert!(admission.contains("validate_daily_moving_average_periods"));
    assert!(
        admission.contains("return Json(json!({\"status\": \"error\", \"message\": message}));")
    );
    for forbidden in [
        "history::fetch",
        "history::context",
        "history_cache::",
        "state.candles",
    ] {
        assert!(
            !admission.contains(forbidden),
            "pre-admission cache lookup: {forbidden}"
        );
    }
    let count = calls.lock().unwrap().len();

    let rejected = execute_strategy_at(state.clone(), indicator_request("sma", 0, "1d"), now)
        .await
        .0;
    assert_eq!(rejected["status"], "error", "{rejected}");
    assert!(
        rejected["message"]
            .as_str()
            .unwrap()
            .contains("기간은 1 이상의 정수여야 합니다"),
        "{rejected}"
    );
    assert_eq!(calls.lock().unwrap().len(), count, "invalid period broker calls");
    // Force a history read so the shortage is based on the provider fixture,
    // not an admission cap or a cache left by the parity/recovery phases.
    std::fs::remove_dir_all(root.join("history-cache")).unwrap();
    let insufficient =
        preview_without_store(state.clone(), indicator_request("sma", 500, "1d"), now).await;
    assert!(calls.lock().unwrap().len() > count, "valid period must read history");
    assert_eq!(insufficient["results"][0]["action"], "HOLD", "{insufficient}");
    assert_eq!(
        insufficient["results"][0]["reason"],
        // All 286 received dates ended by Saturday 00:00Z (UTC label +16h).
        format!("봉 부족(확보 {}봉)", bars.len()),
        "{insufficient}"
    );
    // Only the shortage phase receives 239 bars; parity/recovery keep the full
    // fixture. Discard this test's disposable cache so its older prefix cannot
    // fill the shortened provider response back up to 286 bars.
    provider_bars.lock().unwrap().drain(..bars.len() - 239);
    assert_eq!(provider_bars.lock().unwrap().len(), 239);
    std::fs::remove_dir_all(root.join("history-cache")).unwrap();
    let insufficient =
        preview_without_store(state.clone(), indicator_request("sma", 240, "1d"), now).await;
    assert_eq!(
        insufficient["results"][0]["action"], "HOLD",
        "{insufficient}"
    );
    assert!(insufficient["results"][0]["reason"]
        .as_str()
        .unwrap()
        .contains("봉 부족"));
    // Minute convergence admission happens before any broker or store lookup.
    let count = calls.lock().unwrap().len();
    let capped = preview_without_store(state, indicator_request("ema", 1000, "1m"), now).await;
    assert!(
        capped["warnings"].to_string().contains("과거 봉"),
        "{capped}"
    );
    assert_eq!(calls.lock().unwrap().len(), count);
    println!("SPLIT-P3K4 base/aux/benchmark store IO=0; same-bars signal parity <=1e-6; request window, failure/recovery, shortage and convergence cap verified");
    server.abort();
    std::fs::remove_dir_all(root).unwrap();
}

fn aux_1y_request(target: &str) -> ExecuteRequest {
    serde_json::from_value(json!({
        "stocks":["005930"], "market_session":"J", "signal_timeframe":"1d",
        "builder_state":{"algorithm":{"graph":{
            "entryTrigger":"bar_close", "nodes":[
                {"id":"trigger","kind":"trigger","data":{"trigger":"bar_close"}},
                {"id":"buy","kind":"action","data":{"action":"buy"}},
                {"id":"aux","kind":"indicator","data":{"indicator_id":"sma","params":{"period":2},"series_target":target,"series_timeframe":"1y"}}
            ], "edges":[{"source":"trigger","target":"buy"}]
        }}}
    })).unwrap()
}

/// Daily-only synthetic provider; records every (symbol, period) it is asked for.
async fn periods_server(
    calls: Arc<Mutex<Vec<(String, String)>>>,
) -> (String, tokio::task::JoinHandle<()>) {
    let bars = include_str!("../tests/fixtures/split-p3b/store-daily.csv");
    let rows: Vec<Vec<f64>> = bars
        .lines()
        .map(|l| l.split(',').map(|v| v.parse().unwrap()).collect())
        .collect();
    let rows = Arc::new(rows);
    let app = axum::Router::new().route("/internal/candle-ingestion/history-cache/:symbol", axum::routing::get(
        move |Path(symbol): Path<String>, axum::extract::Query(q): axum::extract::Query<HashMap<String,String>>| {
            let rows = rows.clone(); let calls = calls.clone();
            async move {
                calls.lock().unwrap().push((symbol, q["period"].clone()));
                let from = NaiveDate::parse_from_str(&q["from"], "%Y%m%d").unwrap();
                let to = NaiveDate::parse_from_str(&q["to"], "%Y%m%d").unwrap();
                let out: Vec<_> = rows.iter().filter_map(|v| {
                    let d = chrono::DateTime::from_timestamp(v[0] as i64, 0).unwrap().date_naive();
                    if d < from || d > to { return None; }
                    Some(json!({"stck_bsop_date":d.format("%Y%m%d").to_string(),
                        "stck_oprc":v[1],"stck_hgpr":v[2],"stck_lwpr":v[3],"stck_clpr":v[4],"acml_vol":v[5],
                        "bstp_nmix_oprc":v[1],"bstp_nmix_hgpr":v[2],"bstp_nmix_lwpr":v[3],"bstp_nmix_prpr":v[4]}))
                }).collect();
                (axum::http::StatusCode::OK, Json(json!({"rt_cd":"0","output2":out})))
            }
        }));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}", listener.local_addr().unwrap());
    (url, tokio::spawn(async move { axum::serve(listener, app).await.unwrap(); }))
}

/// SW-P25 F3: auxiliary series on a yearly timeframe (U35) through the preview, with the
/// calendar file missing and then corrupt. Calendar state must neither block the
/// preview nor add log lines; the provider is asked for the yearly period only.
#[tokio::test]
async fn sw_p25_f3_yearly_aux_series_and_calendar_errors_keep_preview_logs_exact() {
    let _guard = history_cache::lock_owner_tests();
    let now = "2026-10-03T00:00:00Z".parse::<chrono::DateTime<chrono::Utc>>().unwrap();
    let root = std::env::temp_dir().join(format!(
        "sw-p25-f3-{}",
        std::time::SystemTime::now().duration_since(std::time::UNIX_EPOCH).unwrap().as_nanos()
    ));
    std::fs::create_dir_all(root.join("shared/market-calendar")).unwrap();
    std::fs::create_dir_all(root.join("shared/catalog/kr")).unwrap();
    std::fs::write(
        root.join("shared/catalog/kr/symbols.json"),
        r#"[{"code":"005930","name":"005930","market":"KOSPI"}]"#,
    )
    .unwrap();
    let calls = Arc::new(Mutex::new(Vec::new()));
    let (url, server) = periods_server(calls.clone()).await;
    let state = Arc::new(series_fetch::tests::n7f_test_state(&root, &url));
    let ledger = root.join("shared/market-calendar/market-ledger.json");
    let messages = |r: &Value| -> Vec<String> {
        r["logs"].as_array().unwrap().iter().map(|l| l["message"].as_str().unwrap().to_string()).collect()
    };
    let mut baseline: Option<Vec<String>> = None;
    for (label, content) in [("missing", None), ("corrupt", Some("{not json")), ("empty", Some(""))] {
        match content {
            Some(text) => std::fs::write(&ledger, text).unwrap(),
            None => {}
        }
        let before = calls.lock().unwrap().len();
        let r = preview_without_store(state.clone(), aux_1y_request("kospi200"), now).await;
        assert_eq!(r["results"][0]["action"], "BUY", "{label}: {r}");
        assert_eq!(r["warnings"], json!([]), "{label}: {r}");
        let lines = messages(&r);
        assert_eq!(lines.len(), 4, "{label}: {r}");
        assert!(lines.iter().all(|m| !m.contains("달력")), "{label}: {r}");
        assert!(r["logs"].as_array().unwrap().iter().all(|l| l["type"] == "info"), "{label}");
        // Timestamps are wall-clock; compare the message sequence only.
        match &baseline {
            Some(first) => assert_eq!(&lines, first, "{label}: log set must not change"),
            None => baseline = Some(lines),
        }
        let new_calls = calls.lock().unwrap()[before..].to_vec();
        assert!(
            new_calls.iter().any(|(symbol, period)| symbol == "2001" && period == "Y"),
            "{label}: yearly aux must read period=Y: {new_calls:?}"
        );
        assert!(
            new_calls.iter().all(|(symbol, period)| matches!((symbol.as_str(), period.as_str()), ("2001", "Y") | ("005930", "D"))),
            "{label}: {new_calls:?}"
        );
        std::fs::remove_dir_all(root.join("history-cache")).ok();
    }
    server.abort();
    std::fs::remove_dir_all(root).unwrap();
}
