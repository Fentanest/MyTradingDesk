use super::*;
use axum::{routing::{get, post}, Router};
use serde_json::json;

#[test]
fn degate_display_input_keeps_partial_zero_volume_and_unmapped_rows() {
    let root = FixtureRoot::new();
    let ts = "2026-10-02T00:00:00Z".parse::<DateTime<Utc>>().unwrap().timestamp();
    // The absent second minute stays absent. A received V=0 row is still raw input.
    let rows = vec![Candle::new(ts, 10.0, 11.0, 9.0, 10.0, 1.0),
        Candle::new(ts + 120, 999.0, 900.0, 1000.0, 998.0, 0.0),
        Candle::new(ts + 180, 40.0, 41.0, 39.0, 40.0, 4.0)];
    for publication in [None, Some("{broken-import")] {
        let path = root.root.join("shared/wts-calendar.json");
        if let Some(raw) = publication { std::fs::write(&path, raw).unwrap(); }
        else { std::fs::remove_file(&path).unwrap(); }
        for tf in ["1m", "3m", "120m", "240m"] {
            let mut r = request(tf); r.from = r.to;
            r.as_of = "2026-10-02T00:03:30Z".parse().unwrap();
            let mut batch = Batch { bars: rows.iter().map(|c| (c.ts, *c)).collect(),
                pending_before: Some(r.from), ..Batch::default() };
            provider::normalize(root.root(), &r, &mut batch).unwrap();
            let input = batch.minute_display.unwrap();
            assert_eq!(input.minutes.iter().map(|m| m.candle).collect::<Vec<_>>(), rows);
            assert_eq!(input.minutes[2].finality, "forming");
            assert_eq!(input.minutes[1].finality, "final");
            assert!(input.sessions.iter().all(|s| !s.complete && !s.pagination_complete));
            assert_eq!(input.sessions[0].window_start, ts);
            assert_eq!(input.sessions[0].first_trade_ts, Some(ts));
            let want = if tf == "1m" { rows.clone() }
                else if tf == "3m" { vec![rows[0], rows[2]] }
                else { vec![Candle::new(ts, 10.0, 41.0, 9.0, 40.0, 5.0)] };
            assert_eq!(batch.bars.values().copied().collect::<Vec<_>>(), want);
        }
    }
}

#[test]
fn degate_display_rows_survive_known_closed_calendar_and_empty_days() {
    let root = FixtureRoot::new();
    let mut r = request("3m"); r.from = "2026-10-03".parse().unwrap(); r.to = r.from;
    r.as_of = "2026-10-03T00:05:00Z".parse().unwrap();
    let ts = r.as_of.timestamp() - 300;
    let row = Candle::new(ts, 999.0, 900.0, 1000.0, 998.0, 0.0);
    let mut batch = Batch { bars: [(ts, row)].into(), ..Batch::default() };
    provider::normalize(root.root(), &r, &mut batch).unwrap();
    assert_eq!(batch.minute_display.unwrap().minutes[0].candle, row);
    assert_eq!(batch.bars[&ts], Candle::new(ts, 998.0, 998.0, 998.0, 998.0, 0.0));
    let input = minute_display::input(root.root(), &r, &Batch::default()).unwrap().unwrap();
    assert!(input.minutes.is_empty() && input.sessions.is_empty());
}

#[test]
fn degate_minute_aggregate_uses_only_positive_volume_prices() {
    let root = FixtureRoot::new();
    let ts = "2026-10-02T00:00:00Z".parse::<DateTime<Utc>>().unwrap().timestamp();
    let rows = vec![Candle::new(ts, 20.0, 19.0, 21.0, 22.0, 0.0),
        Candle::new(ts + 60, 30.0, 31.0, 29.0, 30.0, 3.0)];
    let mut batch = Batch { bars: rows.iter().map(|c| (c.ts, *c)).collect(), ..Batch::default() };
    provider::normalize(root.root(), &request("1m"), &mut batch).unwrap();
    assert_eq!(batch.bars.values().copied().collect::<Vec<_>>(), rows);
    provider::normalize(root.root(), &request("3m"), &mut batch).unwrap();
    let wanted = Candle::new(ts, 30.0, 31.0, 29.0, 30.0, 3.0);
    assert_eq!(batch.bars.values().copied().collect::<Vec<_>>(), vec![wanted]);
    assert!(valid_bar(&wanted));
    // A zero-volume tail must not replace the last traded close either.
    let mut with_tail = rows;
    with_tail.push(Candle::new(ts + 120, 90.0, 80.0, 100.0, 99.0, 0.0));
    assert_eq!(crate::candle_time::aggregate_minute_bars(&with_tail, 3), vec![wanted]);
}

#[test]
fn degate_minute_aggregate_all_zero_uses_last_source_close() {
    let ts = "2026-10-02T00:00:00Z".parse::<DateTime<Utc>>().unwrap().timestamp();
    let rows = [Candle::new(ts, 20.0, 19.0, 21.0, 22.0, 0.0),
        Candle::new(ts + 60, 40.0, 39.0, 41.0, 42.0, 0.0)];
    let wanted = Candle::new(ts, 42.0, 42.0, 42.0, 42.0, 0.0);
    assert_eq!(crate::candle_time::aggregate_minute_bars(&rows, 3), vec![wanted]);
    assert_eq!(crate::candle_time::aggregate_minute_bars(&rows, 1), rows);
    assert!(valid_bar(&wanted));
}

#[test]
fn degate_cache_load_quarantines_invalid_row_with_coordinate_diagnostic() {
    #[derive(Clone)]
    struct Capture(Arc<std::sync::Mutex<Vec<u8>>>);
    impl std::io::Write for Capture {
        fn write(&mut self, bytes: &[u8]) -> std::io::Result<usize> {
            self.0.lock().unwrap().extend_from_slice(bytes);
            Ok(bytes.len())
        }
        fn flush(&mut self) -> std::io::Result<()> { Ok(()) }
    }
    let root = FixtureRoot::new();
    let key = request("3m").key;
    let path = root.path(&key);
    let ts = "2026-10-02T00:00:00Z".parse::<DateTime<Utc>>().unwrap().timestamp();
    let first = candle(ts, 10.0);
    let invalid = Candle::new(ts + 180, 20.0, 31.0, 21.0, 30.0, 3.0);
    let last = candle(ts + 360, 40.0);
    let saved = Saved { key: key.clone(), bars: vec![first, invalid, last],
        pending_before: None, covered_from: None, first_supplied_ts: Some(ts), krx_finality_version: 0, received_at: BTreeMap::new(), };
    save(path.parent().unwrap(), &path, &saved).unwrap();
    let original = std::fs::read(&path).unwrap();
    let capture = Capture(Arc::new(std::sync::Mutex::new(Vec::new())));
    let writer = capture.clone();
    let _logging = tracing::subscriber::set_default(tracing_subscriber::fmt()
        .with_ansi(false).without_time().with_max_level(tracing::Level::WARN)
        .with_writer(move || writer.clone()).finish());
    let loaded = load(&path, &key).unwrap().unwrap();
    assert_eq!(loaded.bars, vec![first, last]);
    assert_eq!(loaded.first_supplied_ts, Some(ts));
    assert_eq!(std::fs::read(&path).unwrap(), original, "reader preserves the source snapshot");
    let diagnostic = String::from_utf8(capture.0.lock().unwrap().clone()).unwrap();
    assert_eq!(diagnostic.matches("history cache row quarantined").count(), 1);
    for field in ["market=kr", "axis=J", "symbol=005930", "timeframe=3m",
        "adjusted=false", "session=J", "reason=\"invalid_ohlcv\""] {
        assert!(diagnostic.contains(field), "missing {field}: {diagnostic}");
    }
    assert!(diagnostic.contains(&format!("ts={}", invalid.ts)), "{diagnostic}");
}

#[tokio::test]
async fn degate_kis_keeps_zero_volume_and_quarantines_only_bad_rows() {
    let root = FixtureRoot::new();
    std::fs::remove_file(root.root.join("shared/wts-calendar.json")).unwrap();
    let row = |day, open, high, low, close, volume| json!({
        "stck_bsop_date":day, "stck_oprc":open, "stck_hgpr":high,
        "stck_lwpr":low, "stck_clpr":close, "acml_vol":volume
    });
    let payload = json!({"rt_cd":"0", "output2":[
        row("20261002", "30", "31", "29", "30", "3"),
        row("20261001", "20", "19", "21", "22", "0"),
        row("20260930", "-10", "11", "9", "10", "1"),
        row("20260929", "bad", "11", "9", "10", "1"),
        row("invalid-date", "10", "11", "9", "10", "1")
    ]});
    let app = Router::new().route("/internal/candle-ingestion/history-cache/:symbol",
        get(move || { let value = payload.clone(); async move { Json(value) } }));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let mut p = BrokerProvider { http: provider::PAGE_HTTP.clone(),
        gateway: format!("http://{}", listener.local_addr().unwrap()), coordinator: None, deadline: None };
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let mut r = request("D"); r.from = "2026-09-29".parse().unwrap(); r.min_bars = 1;
    let response = read(root.root(), &r, &mut p).await.unwrap();
    server.abort();
    let ts = |day: &str| day.parse::<NaiveDate>().unwrap().and_hms_opt(0,0,0).unwrap().and_utc().timestamp();
    let wanted = vec![Candle::new(ts("2026-10-01"),20.0,19.0,21.0,22.0,0.0),
        Candle::new(ts("2026-10-02"),30.0,31.0,29.0,30.0,3.0)];
    assert_eq!(response.bars.iter().map(|b| b.candle).collect::<Vec<_>>(), wanted);
    assert_eq!(load(&root.path(&r.key), &r.key).unwrap().unwrap().bars, wanted);
    assert_eq!(response.provider_calls, 1);
    assert!(response.continuity.iter().filter(|c| c.ts >= ts("2026-10-01")).all(|c| c.state == Health::Healthy));
    assert!(!valid_bar(&Candle::new(ts("2026-10-01"),20.0,19.0,21.0,22.0,1.0)));
    assert!(!valid_bar(&Candle::new(ts("2026-10-01"),0.0,19.0,21.0,22.0,0.0)));
    assert!(!valid_bar(&Candle::new(ts("2026-10-01"),20.0,19.0,21.0,22.0,-1.0)));
}

#[tokio::test]
async fn degate_ls_keeps_normal_rows_when_one_wire_number_is_invalid() {
    let root = FixtureRoot::new();
    std::fs::remove_file(root.root.join("shared/wts-calendar.json")).unwrap();
    let app = Router::new().route("/v2/execute", post(|| async {
        Json(json!({"status":200,"headers":{"tr_cont":"N"},"attempts":1,
            "result":"success","outcome_unknown":false,"payload":{
            "rsp_cd":"00000","g3204OutBlock":{"cts_date":""},"g3204OutBlock1":[
                {"date":"20261002","open":30,"high":31,"low":29,"close":30,"volume":3},
                {"date":"20261001","open":20,"high":19,"low":21,"close":22,"volume":0},
                {"date":"20260930","open":"bad","high":11,"low":9,"close":10,"volume":1}
            ]}}))
    }));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let mut p = BrokerProvider { http: provider::PAGE_HTTP.clone(), gateway: String::new(),
        coordinator: Some(crate::ls_coordinator::Client::test_fixture(format!("http://{}",listener.local_addr().unwrap()))), deadline: None };
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let mut r = request("D"); r.key.market="us".into(); r.key.axis="NAS".into();
    r.key.symbol="AAPL".into(); r.key.session="regular".into(); r.min_bars=1;
    let response = read(root.root(), &r, &mut p).await.unwrap();
    server.abort();
    assert_eq!(response.bars.len(),2);
    assert_eq!(response.bars[0].candle.close,22.0);
    assert_eq!(response.bars[0].candle.volume,0.0);
    assert_eq!(response.bars[1].candle.close,30.0);
    assert_eq!(load(&root.path(&r.key), &r.key).unwrap().unwrap().bars,
        response.bars.iter().map(|b| b.candle).collect::<Vec<_>>());
}

#[test]
fn degate_month_end_visibility_keeps_the_provider_label() {
    let mut r = request("M");
    let c = candle("2026-09-01T00:00:00Z".parse::<DateTime<Utc>>().unwrap().timestamp(), 100.0);
    r.as_of = "2026-09-30T20:59:59Z".parse().unwrap();
    let forming = observed_bar(&r, c).unwrap();
    assert_eq!(forming.candle.ts, c.ts);
    assert_eq!(forming.state, PeriodState::Forming);
    assert!(forming.current_bar);
    r.as_of = "2026-09-30T21:00:00Z".parse().unwrap();
    let closed = observed_bar_received(&r, c, Some(r.as_of)).unwrap();
    assert_eq!(closed.settlement_at, r.as_of.timestamp());
    assert_eq!(closed.state, PeriodState::Closed);
    assert!(!closed.current_bar);
    let mut response = Response::new(&r); response.bars.push(closed); response.verified = true;
    let failed = response.fail(Health::QueryFailed, "provider_query_failed");
    assert_eq!(failed.bars.len(), 1);
    assert_eq!(failed.bars[0].candle, c);
    assert!(!failed.verified);
    assert_eq!(failed.reason.as_deref(), Some("provider_query_failed"));
}

#[test]
fn degate_us_periods_use_period_end_daily_clock() {
    for (tf, end) in [("W", "2026-09-06T20:00:00Z"),
        ("M", "2026-09-30T20:00:00Z"), ("Y", "2026-12-31T21:00:00Z")] {
        let mut r=request(tf); r.key.market="us".into();
        r.key.axis="NAS".into(); r.key.symbol="AAPL".into(); r.key.session="regular".into();
        let c=candle("2026-09-01T00:00:00Z".parse::<DateTime<Utc>>().unwrap().timestamp(), 100.0);
        let end=end.parse::<DateTime<Utc>>().unwrap();
        r.as_of=end-chrono::Duration::seconds(1);
        assert_eq!(observed_bar(&r,c).unwrap().state, PeriodState::Forming);
        r.as_of=end; let closed=observed_bar(&r,c).unwrap();
        assert_eq!(closed.state, PeriodState::Closed);
        assert_eq!(closed.settlement_at,end.timestamp());
        assert_eq!(closed.candle,c);
    }
}

#[tokio::test]
async fn degate_normal_second_page_failure_keeps_first_page_in_response_and_disk() {
    let root = FixtureRoot::new();
    let mut r = request("1m"); r.from = r.to; r.min_bars = 1;
    let path = root.path(&r.key);
    let key=r.key.clone();
    let calls = Arc::new(AtomicUsize::new(0));
    let seen = calls.clone();
    let checkpoint_seen = Arc::new(AtomicUsize::new(0));
    let checked = checkpoint_seen.clone();
    let app = Router::new().route("/internal/candle-ingestion/history-cache/:symbol", get(move || {
        let n = seen.fetch_add(1, Ordering::SeqCst);
        let path = path.clone();
        let key=key.clone();
        let checked = checked.clone();
        async move {
            if n > 0 {
                let saved=load(&path,&key).unwrap().unwrap();
                assert_eq!(saved.bars.len(), 1);
                assert_eq!((saved.bars[0].close, saved.bars[0].volume), (11.0, 3.0));
                checked.store(1, Ordering::SeqCst);
                return (axum::http::StatusCode::BAD_GATEWAY, Json(json!({"error":"down"}))); }
            (axum::http::StatusCode::OK, Json(json!({"rt_cd":"0","output2":[
                {"stck_bsop_date":"20261002","stck_cntg_hour":"090000",
                 "stck_oprc":10,"stck_hgpr":12,"stck_lwpr":9,"stck_prpr":11,"cntg_vol":3}
            ]})))
        }
    }));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let mut p = BrokerProvider { http: provider::PAGE_HTTP.clone(),
        gateway: format!("http://{}", listener.local_addr().unwrap()), coordinator: None, deadline: None };
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let response = read(root.root(), &r, &mut p).await.unwrap();
    server.abort();
    let wanted = vec![Candle::new("2026-10-02T00:00:00Z".parse::<DateTime<Utc>>().unwrap().timestamp(),10.0,12.0,9.0,11.0,3.0)];
    assert_eq!(response.bars.iter().map(|b| b.candle).collect::<Vec<_>>(), wanted);
    assert_eq!(load(&root.path(&r.key), &r.key).unwrap().unwrap().bars, wanted);
    assert_eq!(checkpoint_seen.load(Ordering::SeqCst), 1, "second handler verified the prior checkpoint");
    assert_eq!(calls.load(Ordering::SeqCst), 2);
    assert_eq!(response.provider_calls, 2);
    assert!(!response.verified);
    assert_eq!(response.health, Health::QueryFailed);
    assert_eq!(response.reason.as_deref(), Some("provider_query_failed"));
}

#[tokio::test]
async fn degate_calendar_import_failure_does_not_propagate_to_history() {
    let root = FixtureRoot::new();
    // A malformed import publication fails the real calendar reader.
    std::fs::write(root.root.join("shared/wts-calendar.json"), b"{broken-import").unwrap();
    assert!(crate::wts_calendar::load(root.root()).is_err());
    let mut r = request("M"); r.from = "2026-09-01".parse().unwrap(); r.min_bars = 1;
    let candle = Candle::new("2026-09-01T00:00:00Z".parse::<DateTime<Utc>>().unwrap().timestamp(),20.0,31.0,19.0,30.0,3.0);
    let mut p = Fixture::new(vec![Ok(Batch { bars: [(candle.ts,candle)].into(), received_at: Some(r.as_of), row_received: [(candle.ts, r.as_of)].into(), ..Default::default() })]);
    let response = read(root.root(), &r, &mut p).await.unwrap();
    assert_eq!(response.provider_calls, 1);
    assert!(response.verified);
    assert_eq!(response.reason, None);
    assert_eq!(response.bars[0].candle, candle);
    assert_eq!(load(&root.path(&r.key), &r.key).unwrap().unwrap().bars, vec![candle]);
}
