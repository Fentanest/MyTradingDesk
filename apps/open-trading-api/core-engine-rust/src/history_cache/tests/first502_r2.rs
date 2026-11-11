use super::*;
use axum::{extract::Query, http::{HeaderMap, StatusCode}, routing::{get, post}, Router};
use serde_json::{json, Value};
use std::{collections::HashMap, time::Duration};

// WTS-502-R2: the live 032830 head changed cntg_vol 36 -> 38 while
// interrupted acquisition was waiting. This row was still forming, whereas
// the two closed anchors stayed identical. Never reuse the forming prefix.
#[tokio::test]
async fn first502_r2_forming_prefix_resumes_through_candidate_http() {
    let root = FixtureRoot::new();
    let heads = Arc::new(AtomicUsize::new(0));
    let seen = heads.clone();
    let app = Router::new().route("/internal/candle-ingestion/history-cache/:symbol", get(
        move |Query(q): Query<HashMap<String, String>>, headers: HeaderMap| {
            let at = q["time"].clone();
            let changed = if at == "235959" { seen.fetch_add(1, Ordering::SeqCst) % 2 == 1 } else { false };
            async move {
                if at == "130259" {
                    let bound = headers["X-MTD-History-Page-Deadline-Ms"].to_str().unwrap().to_string();
                    let end = bound.parse::<i64>().unwrap();
                    if end - Utc::now().timestamp_millis() < 1000 {
                        tokio::time::sleep(Duration::from_millis((end - 250 - Utc::now().timestamp_millis()).max(0) as u64)).await;
                        return (StatusCode::REQUEST_TIMEOUT, [("X-MTD-History-Page-Deadline-Ms", bound)], Json(json!({"code":"history_page_expired"})));
                    }
                }
                let times = match at.as_str() {
                    "235959" => vec!["130500", "130400", "130300"],
                    "130259" => vec!["130300", "090000"],
                    "085959" => vec!["090000"],
                    _ => panic!("unexpected cursor {at}"),
                };
                (StatusCode::OK, [("X-MTD-History-Page-Deadline-Ms", String::new())], Json(json!({"rt_cd":"0", "output2":times.into_iter().map(|t| json!({
                    "stck_bsop_date":"20261105", "stck_cntg_hour":t,
                    "stck_oprc":"246000", "stck_hgpr":"247000", "stck_lwpr":"246000", "stck_prpr":"246000",
                    "cntg_vol":if t == "130500" && changed {38} else {36}
                })).collect::<Vec<_>>()})))
            }
        }));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let base = format!("http://{}", listener.local_addr().unwrap());
    let gateway = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let state = Arc::new(crate::state::EngineState {data_root:root.root().into(), gateway_internal_url:base, ..Default::default()});
    let app = Router::new().route("/api/history-cache", post(api)).with_state(state);
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}/api/history-cache", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    for (symbol, tf, window) in [("032830", "3m", "history"), ("086280", "60m", "history"), ("086280", "3m", "today")] {
        let mut r = request(tf); r.key.symbol = symbol.into(); r.key.axis = "UN".into(); r.key.session = "UN".into();
        r.from = "2026-11-05".parse().unwrap(); r.to=r.from; r.as_of="2026-11-05T04:05:15Z".parse().unwrap();
        heads.store(0, Ordering::SeqCst); // each symbol/timeframe starts with the same source head
        for cycle in 0..2 {
            let now=Utc::now().timestamp_millis();
            // The wire lifetime stays 20s; the first request arrives with only
            // 650ms left, reproducing a bounded interrupted walk without a 20s sleep.
            let start=if cycle==0 {now-19_350} else {now};
            let body=json!({"key":r.key,"from":r.from,"to":r.to,"as_of":r.as_of,"min_bars":1,
                "control":{"request_id":format!("{symbol}-{tf}-{cycle}"),"owner_id":"r2-http", "started_at_ms":start,"deadline_ms":start+20_000}});
            let res=reqwest::Client::new().post(&url).json(&body).send().await.unwrap();
            assert_eq!(res.status(),StatusCode::OK);
            let out:Value=res.json().await.unwrap();
            println!("R2_HTTP {}",json!({"symbol":symbol,"period":tf,"window":window,"cycle":cycle,"response":out}));
            if cycle==0 {
                assert_eq!(out["reason"],"history_consumer_expired");
                assert_eq!(out["verified"],false);
                assert_eq!(out["bars"].as_array().unwrap().len(), 1);
                assert_eq!(out["block_new_buy"],true);
                let saved=load(&root.path(&r.key),&r.key).unwrap().unwrap();
                assert_eq!(saved.bars.len(), 1);
                assert_eq!(saved.bars[0].close, 246000.0);
                assert_eq!(saved.bars[0].volume, 108.0);
            } else {
                assert_ne!(out["reason"],"provider_response_invalid");
                assert_eq!(out["verified"],true);
                assert_eq!(out["bars"].as_array().unwrap().last().unwrap()["candle"]["volume"], 108.0);
                assert_ne!(out["health"],"unverified");
            }
        }
    }
    server.abort(); gateway.abort();
}
