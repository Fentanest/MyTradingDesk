use super::*;
use axum::{extract::Path, http::{HeaderMap, StatusCode}, response::IntoResponse, routing::{get, post}, Router};
use serde_json::json;
use std::time::Duration;

// WTS-FIRST502: the gateway's own 15s page deadline can expire before the
// screen's 20s consumer deadline. It is not a failed broker response.
#[tokio::test]
async fn first502_bound_minute_page_expiry_is_pending() {
    const HEADER: &str = "X-MTD-History-Page-Deadline-Ms";
    let root = FixtureRoot::new();
    let app = Router::new().route("/internal/candle-ingestion/history-cache/:symbol", get(
        |Path(symbol): Path<String>, headers: HeaderMap| async move {
            if symbol == "009150" {
                return (StatusCode::REQUEST_TIMEOUT, Json(json!({"code":"history_page_expired"}))).into_response();
            }
            if symbol == "009151" {
                return (StatusCode::REQUEST_TIMEOUT, [(HEADER, headers[HEADER].to_str().unwrap().to_string())], Json(json!({"code":"history_page_expired"}))).into_response();
            }
            let binding = headers[HEADER].to_str().unwrap().to_string();
            let deadline = binding.parse::<i64>().unwrap();
            tokio::time::sleep(Duration::from_millis(
                (deadline - 250 - Utc::now().timestamp_millis()).max(0) as u64)).await;
            (StatusCode::REQUEST_TIMEOUT, [(HEADER, binding)],
                Json(json!({"code":"history_page_expired", "message":"조회 시간 종료", "details":null})))
                .into_response()
        }));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let gateway = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let state = crate::state::EngineState { data_root: root.root().into(),
        gateway_internal_url: gateway, ..Default::default() };
    let app = Router::new().route("/api/history-cache", post(api)).with_state(Arc::new(state));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}/api/history-cache", listener.local_addr().unwrap());
    let candidate = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    for (symbol, tf, pending) in [("007310", "60m", true), ("004170", "3m", true),
        ("009150", "60m", false), ("009151", "60m", false)] {
        let mut r = request(tf); r.from = r.to; r.key.symbol = symbol.into();
        assert!(!root.path(&r.key).exists(), "candidate must start with no saved cache");
        let now = Utc::now().timestamp_millis();
        let started = std::time::Instant::now();
        let response = reqwest::Client::new().post(&url).json(&json!({
            "key":r.key, "from":r.from, "to":r.to, "as_of":r.as_of, "min_bars":1,
            "control":{"request_id":symbol,"owner_id":"first502-http", "started_at_ms":now,"deadline_ms":now+20_000}
        })).send().await.unwrap();
        assert_eq!(response.status(), StatusCode::OK);
        let out: serde_json::Value = response.json().await.unwrap();
        println!("FIRST502_HTTP {}", json!({"symbol":symbol,"period":tf,
            "elapsed_ms":started.elapsed().as_millis(), "response":out}));
        assert_eq!(out["reason"], if pending { "history_consumer_expired" } else { "provider_query_failed" });
        assert_eq!(out["verified"], false);
        assert_eq!(out["block_new_buy"], true);
        assert_eq!(out["block_additional_entry"], true);
        assert_eq!(out["bars"].as_array().unwrap().len(), 0);
        assert!(out["minute_display"].is_null());
        if !pending { assert!(!root.path(&r.key).exists(), "failure cannot save a snapshot"); }
    }
    candidate.abort();
    server.abort();
}

// The shared reader must not mistake an interrupted overlap check for a
// completed page that genuinely omitted the anchors. Received values survive.
#[tokio::test]
async fn first502_interrupted_overlap_is_pending_in_both_markets() {
    let root = FixtureRoot::new();
    for market in ["kr", "us"] {
        let mut r = request("3m"); r.from = r.to; r.min_bars = 1;
        r.key.symbol = "004170".into();
        if market == "us" {
            r.key.market = market.into(); r.key.axis = "NAS".into();
            r.key.symbol = "AAPL".into(); r.key.session = "regular".into();
        }
        // Both broker transports supply source 1m rows, not prebuilt 3m bars.
        let mut source_request = r.clone();
        source_request.key.timeframe = "1m".into();
        let source = full(root.root(), &source_request);
        let seeded = read(root.root(), &r, &mut Fixture::new(vec![Ok(source.clone())])).await.unwrap();
        assert!(seeded.verified && !seeded.bars.is_empty(), "{market}: {:?}", seeded.reason);
        let saved = load(&root.path(&r.key), &r.key).unwrap().unwrap().bars;
        let pending = Batch { pending_before: Some(r.to), ..Batch::default() };
        let out = read(root.root(), &r, &mut Fixture::new(vec![Ok(pending)])).await.unwrap();
        println!("FIRST502 {market}/{} interrupted health={:?} reason={:?} bars={}", r.key.symbol, out.health, out.reason, out.bars.len());
        assert_eq!(out.reason.as_deref(), Some("history_backfill_in_progress"));
        assert!(!out.verified && out.block_new_buy && out.block_additional_entry);
        assert_eq!(out.bars.iter().map(|b| b.candle).collect::<Vec<_>>(), saved);
        assert_eq!(load(&root.path(&r.key), &r.key).unwrap().unwrap().bars, saved);
        let absent = read(root.root(), &r, &mut Fixture::new(vec![Ok(Batch::default())])).await.unwrap();
        assert_eq!(absent.reason.as_deref(), Some("overlap_verification_unavailable"));
        assert_eq!(load(&root.path(&r.key), &r.key).unwrap().unwrap().bars, saved);
        let resumed = read(root.root(), &r, &mut Fixture::new(vec![Ok(source)])).await.unwrap();
        assert!(resumed.verified && !resumed.bars.is_empty());
    }
}
