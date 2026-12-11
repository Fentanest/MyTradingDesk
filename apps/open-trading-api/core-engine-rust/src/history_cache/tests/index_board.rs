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
        assert_eq!(response.health, Health::Gap, "{tf}: IGW40011 must classify as empty gap");
        assert_eq!(response.reason.as_deref(), Some("insufficient_closed_history"), "{tf}: unexpected reason");
        assert!(response.verified, "{tf}: completed empty query is verified");
        server.abort();
    }
}

async fn t3518_static_payload_mock(payload: Value) -> (String, tokio::task::JoinHandle<()>) {
    let app = Router::new().route("/v2/execute", post(move || {
        let payload = payload.clone();
        async move {
            Json(json!({"status": 200, "attempts": 1, "result": "success", "outcome_unknown": false, "error": null,
                "headers": {"tr_cont": "N", "tr_cont_key": ""}, "payload": payload}))
        }
    }));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}", listener.local_addr().unwrap());
    (url, tokio::spawn(async move { axum::serve(listener, app).await.unwrap() }))
}

/// Live-observed SPX/DJI minute behavior: LS t3518 returns rsp_cd=00000 with
/// "자료가 존재하지 않습니다." and omits t3518OutBlock1. That is a normal no-data
/// response (same principle as IGW40011), never provider_response_invalid.
/// Genuine schema breakage and non-success business codes must stay failures.
#[tokio::test]
async fn t3518_rsp_00000_no_data_is_not_provider_response_invalid() {
    // 1. Normal t3518 no-data (SPX/DJI minute & daily) -> Gap + insufficient_closed_history (never invalid/query_failed).
    for tf in ["1m", "15m", "D"] {
        let root = FixtureRoot::new();
        let (url, server) = t3518_static_payload_mock(
            json!({"rsp_cd": "00000", "rsp_msg": "자료가 존재하지 않습니다."}),
        ).await;
        let r = us_index_request(tf);
        let response = super::super::read(root.root(), &r, &mut broker(&url)).await.unwrap();
        assert!(response.bars.is_empty() && response.display_bars.is_empty(), "{tf}: fake bar created");
        assert_eq!(response.health, Health::Gap, "{tf}: expected Gap, got {:?} ({:?})", response.health, response.reason);
        assert_eq!(response.reason.as_deref(), Some("insufficient_closed_history"), "{tf}: must not be provider_response_invalid");
        assert!(response.verified, "{tf}: normal no-data is verified");
        server.abort();
    }
    // 2. Non-success rsp_cd with the same message must remain QueryFailed (never masked as no-data).
    {
        let root = FixtureRoot::new();
        let (url, server) = t3518_static_payload_mock(
            json!({"rsp_cd": "09999", "rsp_msg": "자료가 존재하지 않습니다.", "t3518OutBlock": {}}),
        ).await;
        let response = super::super::read(root.root(), &us_index_request("15m"), &mut broker(&url)).await.unwrap();
        assert_eq!(response.health, Health::QueryFailed);
        assert_eq!(response.reason.as_deref(), Some("provider_query_failed"));
        server.abort();
    }
    // 3. Missing t3518OutBlock1 WITHOUT the no-data message must remain provider_response_invalid.
    {
        let root = FixtureRoot::new();
        let (url, server) = t3518_static_payload_mock(
            json!({"rsp_cd": "00000", "rsp_msg": "정상처리"}),
        ).await;
        let response = super::super::read(root.root(), &us_index_request("15m"), &mut broker(&url)).await.unwrap();
        assert_eq!(response.health, Health::Unverified);
        assert_eq!(response.reason.as_deref(), Some("provider_response_invalid"));
        server.abort();
    }
    // 4. Contradictory payload (no-data message + non-empty OutBlock1) must remain provider_response_invalid.
    {
        let root = FixtureRoot::new();
        let (url, server) = t3518_static_payload_mock(json!({
            "rsp_cd": "00000",
            "rsp_msg": "자료가 존재하지 않습니다.",
            "t3518OutBlock1": [{"date": "20261204", "time": "100000", "open": "100", "high": "101", "low": "99", "price": "100", "volume": "1"}]
        })).await;
        let response = super::super::read(root.root(), &us_index_request("15m"), &mut broker(&url)).await.unwrap();
        assert_eq!(response.health, Health::Unverified);
        assert_eq!(response.reason.as_deref(), Some("provider_response_invalid"));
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

/// MAX_PAGES must report "unread rest" only when more pages are really needed.
/// Mock pages end on 11-26, 11-21, 11-16 (calls 1..3).
async fn capped_read(from: &str) -> (usize, Response) {
    let mut r = us_index_request("D");
    r.from = from.parse().unwrap();
    r.min_bars = 1;
    let root = FixtureRoot::new();
    let (url, seen, server) = t3518_mock(true).await;
    let response = provider::MAX_PAGES.scope(Some(3), super::super::read(root.root(), &r, &mut broker(&url))).await.unwrap();
    let calls = seen.lock().unwrap().len();
    server.abort();
    (calls, response)
}

#[tokio::test]
async fn page_cap_does_not_report_unread_history_when_range_is_already_covered() {
    // Page 3 ends on 11-16 < from 11-18: the requested range is complete at the cap.
    let (calls, response) = capped_read("2026-11-18").await;
    assert_eq!(calls, 3);
    assert!(!response.bars.is_empty());
    assert_eq!(response.health, Health::Healthy, "reason={:?}", response.reason);
    assert!(response.reason.is_none(), "{:?}", response.reason);
}

#[tokio::test]
async fn page_cap_reports_unread_history_when_range_is_not_covered() {
    // Page 3 ends on 11-16 >= from 11-10: more pages would be needed.
    let (calls, response) = capped_read("2026-11-10").await;
    assert_eq!(calls, 3);
    assert!(!response.bars.is_empty(), "received bars must be kept");
    assert_ne!(response.health, Health::Healthy);
}

struct Seq { first: Vec<(&'static str, &'static str, f64)>, tail: Vec<(&'static str, &'static str, f64)>, reads: usize }
fn seq_batch(rows: &[(&'static str, &'static str, f64)]) -> Batch {
    let mut batch = Batch::default();
    for (t, at, close) in rows {
        let ts = format!("2026-12-04T{t}Z").parse::<DateTime<Utc>>().unwrap().timestamp();
        batch.bars.insert(ts, candle(ts, *close));
        batch.row_received.insert(ts, format!("2026-12-04T{at}Z").parse().unwrap());
    }
    batch.received_at = batch.row_received.values().max().copied();
    batch
}
impl Provider for Seq {
    async fn fetch(&mut self, _r: &Request, calls: &mut usize) -> Result<Batch, Failure> {
        *calls += 2; // two pages
        self.reads += 1;
        // The second request sees the same closed bars and a changed forming close.
        Ok(seq_batch(if self.reads == 1 { &self.first } else { &self.tail }))
    }
    async fn fetch_tail(&mut self, _r: &Request, calls: &mut usize, _since: i64) -> Result<Batch, Failure> {
        *calls += 1;
        Ok(seq_batch(&self.tail))
    }
}
fn seq() -> Seq {
    Seq {
        // 15:00 bar ends 15:15 but was received 15:05: forming.
        first: vec![("14:30:00", "15:05:00", 100.0), ("14:45:00", "15:05:00", 101.0), ("15:00:00", "15:05:00", 102.0)],
        tail: vec![("14:30:00", "15:06:00", 100.0), ("14:45:00", "15:06:00", 101.0), ("15:00:00", "15:06:00", 103.0)],
        reads: 0,
    }
}
fn seq_request(as_of: &str) -> Request {
    let mut r = us_index_request("15m");
    r.from = "2026-12-04".parse().unwrap();
    r.min_bars = 1;
    r.as_of = as_of.parse().unwrap();
    r
}

/// Two-page first read keeps the forming tail bar in the answer but not in the store; when the
/// forming bar's close changes, the next request neither discards the stored window nor re-walks.
#[tokio::test]
async fn forming_tail_change_does_not_discard_or_rewalk() {
    let forming = "2026-12-04T15:00:00Z".parse::<DateTime<Utc>>().unwrap().timestamp();
    let root = FixtureRoot::new();
    let first = super::super::read(root.root(), &seq_request("2026-12-04T15:10:00Z"), &mut seq()).await.unwrap();
    assert_eq!(first.provider_calls, 2);
    assert!(first.bars.iter().any(|b| b.candle.ts == forming && b.candle.close == 102.0), "forming bar stays in the answer");
    let key = seq_request("2026-12-04T15:10:00Z").key;
    let stored: Vec<i64> = segments::load_v2(root.root(), &key, None, Some(("2026-12-04".parse().unwrap(), "2026-12-04".parse().unwrap())))
        .unwrap().map(|s| s.saved.bars.iter().map(|c| c.ts).collect()).unwrap_or_default();
    assert!(!stored.contains(&forming) && stored.len() == 2, "{stored:?}");
    let mut provider = seq();
    provider.reads = 1;
    let second = super::super::read(root.root(), &seq_request("2026-12-04T15:12:00Z"), &mut provider).await.unwrap();
    assert!(!second.discarded, "changed forming close must not discard the stored window");
    // Index minutes have no tail-splice lane (that is the observation-bearing equity path), so the
    // second request is one bounded provider read of the window, never a discard + extra walk.
    assert_eq!(second.provider_calls, 2, "one windowed read, no re-walk after a discard");
    assert!(second.bars.iter().any(|b| b.candle.ts == forming && b.candle.close == 103.0));
}

/// Watch-bot consumers get the same bars/state/health as any other reader, forming tail included.
#[tokio::test]
async fn watch_bot_response_keeps_forming_bar_unchanged() {
    let forming = "2026-12-04T15:00:00Z".parse::<DateTime<Utc>>().unwrap().timestamp();
    let normal = {
        let root = FixtureRoot::new();
        super::super::read(root.root(), &seq_request("2026-12-04T15:10:00Z"), &mut seq()).await.unwrap()
    };
    let root = FixtureRoot::new();
    let bot = super::super::read_for_consumer(root.root(), &seq_request("2026-12-04T15:10:00Z"), &mut seq(), true).await.unwrap();
    assert!(bot.bars.iter().any(|b| b.candle.ts == forming && b.candle.close == 102.0));
    assert_eq!(serde_json::to_value(&bot.bars).unwrap(), serde_json::to_value(&normal.bars).unwrap());
    assert_eq!(bot.health, normal.health);
}
