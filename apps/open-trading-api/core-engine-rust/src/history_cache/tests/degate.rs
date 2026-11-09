use super::*;
use axum::{routing::{get, post}, Router};
use serde_json::json;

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
    r.as_of = "2026-09-30T15:59:59Z".parse().unwrap();
    let forming = observed_bar(&r, c).unwrap();
    assert_eq!(forming.candle.ts, c.ts);
    assert_eq!(forming.state, PeriodState::Forming);
    assert!(forming.current_bar);
    r.as_of = "2026-09-30T16:00:00Z".parse().unwrap();
    let closed = observed_bar(&r, c).unwrap();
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
