//! K2-6 / K2-9: US index board first screen — forming bars are never stored, the caller's
//! lane and page cap reach the coordinator, and an LS no-data answer creates no bars.
use super::*;
use axum::{routing::post, Router};
use serde_json::{json, Value};
use std::sync::Mutex;

fn us_index_request(tf: &str) -> Request {
    Request {
        key: Key { market: "us".into(), axis: "SPI".into(), symbol: "SPI@SPX".into(), timeframe: tf.into(),
            adjusted: true, session: "regular".into() },
        from: "2026-06-01".parse().unwrap(), to: "2026-12-04".parse().unwrap(),
        as_of: "2026-12-05T00:00:00Z".parse().unwrap(), min_bars: 500,
    }
}

fn batch_with(key: &Key, rows: &[(i64, &str)]) -> Batch {
    let mut batch = Batch::default();
    for (ts, received) in rows {
        batch.bars.insert(*ts, candle(*ts, 100.0));
        batch.row_received.insert(*ts, received.parse().unwrap());
    }
    let _ = key;
    batch
}

#[test]
fn forming_us_index_bar_is_dropped_from_storage_and_coverage_cut_to_last_closed() {
    let r = us_index_request("D");
    let day = |d: &str| format!("{d}T00:00:00Z").parse::<DateTime<Utc>>().unwrap().timestamp();
    // 12-03 closed (received after its 16:00 ET close), 12-04 received during the session.
    let mut batch = batch_with(&r.key, &[(day("2026-12-03"), "2026-12-04T05:00:00Z"), (day("2026-12-04"), "2026-12-04T15:00:00Z")]);
    let mut coverage = Some(segments::Coverage { from: r.from, to: r.to, as_of: r.as_of, complete: true });
    assert!(!filter_forming_us_index_storage(&r, &mut batch, &mut coverage).unwrap());
    assert_eq!(batch.bars.keys().copied().collect::<Vec<_>>(), vec![day("2026-12-03")]);
    assert_eq!(batch.row_received.len(), 1);
    assert_eq!(coverage.unwrap().to, "2026-12-03".parse::<NaiveDate>().unwrap());
    // A mid-page checkpoint carries no coverage: only the bars are filtered.
    let mut batch = batch_with(&r.key, &[(day("2026-12-04"), "2026-12-04T15:00:00Z")]);
    let mut none = None;
    assert!(filter_forming_us_index_storage(&r, &mut batch, &mut none).unwrap(), "all-forming batch must not be written");
    // A bar without receipt evidence is not proven closed.
    let mut batch = Batch::default();
    batch.bars.insert(day("2026-12-03"), candle(day("2026-12-03"), 100.0));
    assert!(filter_forming_us_index_storage(&r, &mut batch, &mut None).unwrap());
    // Other keys are untouched: US stock and KR index.
    for key in [Key { axis: "NAS".into(), symbol: "AAPL".into(), ..r.key.clone() },
                Key { market: "kr".into(), axis: "J".into(), symbol: "0001".into(), ..r.key.clone() }] {
        let request = Request { key: key.clone(), ..r.clone() };
        let mut batch = batch_with(&key, &[(day("2026-12-04"), "2026-12-04T15:00:00Z")]);
        assert!(!filter_forming_us_index_storage(&request, &mut batch, &mut None).unwrap());
        assert_eq!(batch.bars.len(), 1);
    }
}

async fn t3518_mock(pages: bool) -> (String, Arc<Mutex<Vec<Value>>>, tokio::task::JoinHandle<()>) {
    let seen = Arc::new(Mutex::new(Vec::<Value>::new()));
    let log = seen.clone();
    let app = Router::new().route("/v2/execute", post(move |Json(body): Json<Value>| {
        let n = { let mut s = log.lock().unwrap(); s.push(body.clone()); s.len() };
        async move {
            let (rsp, rows, more) = if pages {
                let day = chrono::NaiveDate::from_ymd_opt(2026, 12, 1).unwrap() - chrono::Duration::days(5 * n as i64);
                ("00000", vec![json!({"date": day.format("%Y%m%d").to_string(), "time": "", "open": "100", "high": "101",
                    "low": "99", "price": "100", "volume": "10"})], true)
            } else { ("IGW40011", vec![], false) };
            let next = rows.last().map(|r| r["date"].clone()).unwrap_or(json!(""));
            let mut payload = json!({"rsp_cd": rsp, "t3518OutBlock": {"cts_date": next, "cts_time": ""}});
            if !rows.is_empty() { payload["t3518OutBlock1"] = Value::Array(rows); }
            Json(json!({"status": 200, "attempts": 1, "result": "success", "outcome_unknown": false, "error": null,
                "headers": {"tr_cont": if more {"Y"} else {"N"}, "tr_cont_key": "next"}, "payload": payload}))
        }
    }));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}", listener.local_addr().unwrap());
    (url, seen, tokio::spawn(async move { axum::serve(listener, app).await.unwrap() }))
}

fn broker(url: &str) -> BrokerProvider {
    BrokerProvider { http: provider::PAGE_HTTP.clone(), gateway: url.into(),
        coordinator: Some(crate::ls_coordinator::Client::test_fixture(url.into())), deadline: None }
}

#[tokio::test]
async fn caller_lane_and_page_cap_reach_the_coordinator_default_stays_background() {
    let r = us_index_request("D");
    // Default: background lane, walks until the requested floor.
    let root = FixtureRoot::new();
    let (url, seen, server) = t3518_mock(true).await;
    let mut short = r.clone();
    short.from = "2026-11-15".parse().unwrap();
    let _ = super::super::read(root.root(), &short, &mut broker(&url)).await.unwrap();
    {
        let seen = seen.lock().unwrap();
        assert!(seen.len() > 3, "default walk must not be capped: {}", seen.len());
        assert!(seen.iter().all(|b| b["lane"] == "background-repair/backfill"));
    }
    server.abort();
    drop(root); // FixtureRoot holds the owner-test lock.
    // Board first screen: interactive lane, three pages, received bars preserved.
    let root = FixtureRoot::new();
    let (url, seen, server) = t3518_mock(true).await;
    let response = provider::LS_CALL_LANE.scope(Some("interactive-market-data"),
        provider::MAX_PAGES.scope(Some(3), super::super::read(root.root(), &r, &mut broker(&url)))).await.unwrap();
    {
        let seen = seen.lock().unwrap();
        assert_eq!(seen.len(), 3);
        assert!(seen.iter().all(|b| b["lane"] == "interactive-market-data"));
    }
    assert!(!response.display_bars.is_empty() || !response.bars.is_empty(), "received bars kept at the cap");
    assert_ne!(response.health, Health::Healthy, "unread history must not be reported complete");
    server.abort();
}

#[tokio::test]
async fn t3518_no_data_creates_no_bars() {
    for tf in ["D", "15m"] {
        let root = FixtureRoot::new();
        let (url, _seen, server) = t3518_mock(false).await;
        let r = us_index_request(tf);
        let response = super::super::read(root.root(), &r, &mut broker(&url)).await.unwrap();
        assert!(response.bars.is_empty() && response.display_bars.is_empty(), "{tf}: fake bar from empty LS answer");
        assert!(response.reason.as_deref() != Some("provider_query_failed"), "{tf}: no-data is not a failure");
        server.abort();
    }
}

#[tokio::test]
async fn invalid_call_lane_and_max_pages_are_rejected_with_400() {
    let r = us_index_request("D");
    for extra in [json!({"call_lane": "execution/account-critical"}), json!({"max_pages": 0}), json!({"max_pages": 129})] {
        let mut body = json!({"key": r.key, "from": r.from, "to": r.to, "as_of": r.as_of, "min_bars": 1});
        body.as_object_mut().unwrap().extend(extra.as_object().unwrap().clone());
        let input: control::HttpRequest = serde_json::from_value(body).unwrap();
        let err = api(State(Arc::new(crate::state::EngineState::default())), Json(input)).await.unwrap_err();
        assert_eq!(err.0, StatusCode::BAD_REQUEST);
    }
}

struct Mixed(Vec<(i64, &'static str)>);
impl Provider for Mixed {
    async fn fetch(&mut self, _r: &Request, calls: &mut usize) -> Result<Batch, Failure> {
        *calls += 1;
        let mut batch = Batch::default();
        for (ts, at) in &self.0 {
            batch.bars.insert(*ts, candle(*ts, 100.0));
            batch.row_received.insert(*ts, at.parse().unwrap());
        }
        batch.received_at = Some("2026-12-04T15:05:00Z".parse().unwrap());
        Ok(batch)
    }
}

/// The answer keeps the forming bar, but nothing forming is saved (15m = direct v2 segments).
#[tokio::test]
async fn forming_index_bar_stays_in_the_response_but_not_in_the_store() {
    let at = |t: &str| format!("2026-12-04T{t}Z").parse::<DateTime<Utc>>().unwrap().timestamp();
    let (closed, forming) = (at("14:30:00"), at("14:45:00"));
    let mut r = us_index_request("15m");
    r.from = "2026-12-04".parse().unwrap();
    r.min_bars = 1;
    r.as_of = "2026-12-04T15:10:00Z".parse().unwrap();
    let root = FixtureRoot::new();
    // 14:30 bar ends 14:45 (received 15:05: closed); 14:45 bar ends 15:00 but was received 14:50: forming.
    let mut p = Mixed(vec![(closed, "2026-12-04T15:05:00Z"), (forming, "2026-12-04T14:50:00Z")]);
    let response = super::super::read(root.root(), &r, &mut p).await.unwrap();
    assert!(response.bars.iter().any(|b| b.candle.ts == forming), "response must keep the forming bar");
    let stored = segments::load_v2(root.root(), &r.key, None, Some((r.from, r.to))).unwrap();
    let stored_ts: Vec<i64> = stored.map(|s| s.saved.bars.iter().map(|c| c.ts).collect()).unwrap_or_default();
    assert!(!stored_ts.contains(&forming), "forming bar was stored: {stored_ts:?}");
    assert!(stored_ts.contains(&closed), "closed bar must still be stored: {stored_ts:?}");
}
