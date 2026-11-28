use super::*;

/// `provider_received` marks exactly the returned bars the provider delivered in
/// this call. A failed refresh that only brought an earlier bar (outside the
/// requested window) leaves the in-window stored bar unmarked, so a consumer never
/// reads a replay of saved data as a fresh observation of that bar.
#[tokio::test]
async fn provider_received_marks_only_bars_delivered_inside_the_returned_window() {
    let root = FixtureRoot::new();
    let r = request("D");
    let all = full(root.root(), &r);
    read(root.root(), &r, &mut Fixture::new(vec![Ok(all.clone())])).await.unwrap();
    let (&first_ts, &first) = all.bars.first_key_value().unwrap();
    let (&last_ts, &last) = all.bars.last_key_value().unwrap();
    let mut narrow = r.clone();
    narrow.from = provider::bar_date(&narrow.key, last_ts).unwrap();
    narrow.to = narrow.from;

    let failure = Failure { health: Health::QueryFailed, reason: "fixture_failure" };
    let outside = Batch { received_at: Some(r.as_of), bars: [(first_ts, first)].into_iter().collect(),
        failure: Some(Failure { health: failure.health, reason: failure.reason }), ..Batch::default() };
    let replayed = read(root.root(), &narrow, &mut Fixture::new(vec![Ok(outside.clone()), Ok(outside)])).await.unwrap();
    assert_eq!(replayed.bars.iter().map(|b| b.candle.ts).collect::<Vec<_>>(), vec![last_ts]);
    assert!(!replayed.bars[0].provider_received, "an out-of-window receipt is not an observation of the returned bar");
    assert!(replayed.latest_received.is_none(), "no confirmation of the newest returned bar");

    let inside = Batch { received_at: Some(r.as_of), bars: [(last_ts, last)].into_iter().collect(), ..Batch::default() };
    let fresh = read(root.root(), &narrow, &mut Fixture::new(vec![Ok(inside.clone()), Ok(inside)])).await.unwrap();
    assert!(fresh.bars.iter().any(|b| b.candle.ts == last_ts && b.provider_received));
}

/// The confirmation of the newest returned bar is stated only when that very bar was
/// delivered, with the time of the page that carried it: an earlier bar's correction
/// is returned as received but does not confirm the newest stored bar, and a later
/// failure does not move the receipt time.
#[tokio::test]
async fn latest_received_names_the_newest_bar_only_when_it_was_delivered() {
    let root = FixtureRoot::new();
    let r = request("D");
    let all = full(root.root(), &r);
    read(root.root(), &r, &mut Fixture::new(vec![Ok(all.clone())])).await.unwrap();
    let keys: Vec<i64> = all.bars.keys().copied().collect();
    let (earlier, newest) = (keys[keys.len() - 2], keys[keys.len() - 1]);
    let failure = Failure { health: Health::QueryFailed, reason: "fixture_failure" };

    // A corrected (earlier) bar arrives, the newest is the stored one.
    let corrected = Candle { close: 101.0, ..all.bars[&earlier] };
    let batch = Batch { received_at: Some(r.as_of), bars: [(earlier, corrected)].into_iter().collect(),
        failure: Some(Failure { health: failure.health, reason: failure.reason }), ..Batch::default() };
    let out = read(root.root(), &r, &mut Fixture::new(vec![Ok(batch.clone()), Ok(batch)])).await.unwrap();
    let flags: Vec<(i64, f64, bool)> = out.bars.iter().rev().take(2).rev()
        .map(|b| (b.candle.ts, b.candle.close, b.provider_received)).collect();
    assert_eq!(flags, vec![(earlier, 101.0, true), (newest, 100.0, false)]);
    assert!(out.latest_received.is_none(), "an earlier bar's receipt must not confirm the stored newest bar");

    // The newest bar itself is received at T1; the walk fails afterwards.
    let t1: DateTime<Utc> = "2026-10-05T11:12:13Z".parse().unwrap();
    let batch = Batch { received_at: Some(t1), bars: [(newest, all.bars[&newest])].into_iter().collect(),
        row_received: [(newest, t1)].into_iter().collect(),
        failure: Some(Failure { health: failure.health, reason: failure.reason }), ..Batch::default() };
    let out = read(root.root(), &r, &mut Fixture::new(vec![Ok(batch.clone()), Ok(batch)])).await.unwrap();
    let got = out.latest_received.expect("newest bar was delivered");
    assert_eq!((got.ts, got.at), (newest, t1));
}

/// Real BrokerProvider over a loopback coordinator: the walk reads two physical
/// pages (newest 2025-03-03 first, then 2024-12-02 after a 300 ms wait). The newest
/// bar's confirmation time must not include the second page's wait: it is at most the
/// moment the second request started. Same for D and for the year built from months.
async fn page_clock(tf: &str) {
    use serde_json::{json, Value};
    let root = FixtureRoot::new();
    let second_start = Arc::new(std::sync::Mutex::new(None));
    let marker = second_start.clone();
    let app = axum::Router::new().route("/v2/execute", axum::routing::post(move |Json(v): Json<Value>| {
        let second_start = second_start.clone();
        async move {
            let first = v["body"]["t3518InBlock"]["cts_date"].as_str() == Some("");
            let date = if first { "20250303" } else { "20241202" };
            if !first {
                *second_start.lock().unwrap() = Some(Utc::now());
                tokio::time::sleep(std::time::Duration::from_millis(300)).await;
            }
            Json(json!({"status":200,"headers":{"tr_cont":if first {"Y"} else {"N"},"tr_cont_key":"next"},"payload":{
                "rsp_cd":"00000","t3518OutBlock":{"cts_date":if first {"20241202"} else {""}},
                "t3518OutBlock1":[{"date":date,"open":1,"high":2,"low":1,"price":2,"volume":1}]},
                "sent_at":"fixture","attempts":1,"result":"success","outcome_unknown":false,"error":null}))
        }
    }));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap(); });
    let mut p = provider::BrokerProvider { http: provider::PAGE_HTTP.clone(), gateway: String::new(),
        coordinator: Some(crate::ls_coordinator::Client::test_fixture(url)), deadline: None };
    let mut r = request(tf);
    r.key.market = "us".into(); r.key.symbol = "SPI@SPX".into(); r.key.axis = "SPI".into(); r.key.session = "regular".into();
    r.from = "2024-01-01".parse().unwrap(); r.to = "2025-12-31".parse().unwrap(); r.min_bars = 1;
    let out = read(root.root(), &r, &mut p).await.unwrap();
    server.abort();
    assert_eq!(out.bars.len(), 2);
    assert_eq!(out.provider_calls, 2);
    let receipt = out.latest_received.expect("the newest bar was delivered by the first page");
    assert_eq!(receipt.ts, out.bars.last().unwrap().candle.ts);
    let boundary = marker.lock().unwrap().unwrap();
    assert!(receipt.at <= boundary, "{tf}: the newest bar's time ({}) includes the later page wait (second request started {boundary})", receipt.at);
}

#[tokio::test]
async fn latest_received_time_is_the_carrying_page_not_the_end_of_the_walk_daily() {
    page_clock("D").await;
}

#[tokio::test]
async fn latest_received_time_is_the_carrying_page_not_the_end_of_the_walk_year() {
    page_clock("Y").await;
}
