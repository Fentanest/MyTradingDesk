//! LIVE5-R1: real provider pagination against a capped, delayed KIS fixture.
use super::*;
use axum::{extract::Query, routing::get, Router};
use serde_json::json;
use std::time::{Duration, Instant};

#[tokio::test]
async fn live5_daily_full_window_does_not_fetch_the_same_replacement_twice() {
    let root = FixtureRoot::new();
    let price = Arc::new(AtomicUsize::new(100));
    let request_log = Arc::new(std::sync::Mutex::new(Vec::new()));
    let source_price = price.clone();
    let log = request_log.clone();
    let app = Router::new().route(
        "/internal/candle-ingestion/history-cache/:symbol",
        get(move |Query(q): Query<std::collections::HashMap<String, String>>| {
            let price = source_price.load(Ordering::SeqCst);
            let log = log.clone();
            async move {
                // Fixed single-page latency. The Go budget fixture separately
                // measures the existing key-wide lease and 200ms pacing.
                tokio::time::sleep(Duration::from_millis(250)).await;
                let from = NaiveDate::parse_from_str(&q["from"], "%Y%m%d").unwrap();
                let mut day = NaiveDate::parse_from_str(&q["to"], "%Y%m%d").unwrap();
                let mut rows = Vec::new();
                while day >= from && rows.len() < 100 {
                    if day.weekday().num_days_from_monday() < 5 {
                        rows.push(json!({"stck_bsop_date":day.format("%Y%m%d").to_string(),
                            "stck_oprc":price, "stck_hgpr":price+1, "stck_lwpr":price-1,
                            "stck_clpr":price, "acml_vol":10, "flng_cls_code":"00"}));
                    }
                    day = day.pred_opt().unwrap();
                }
                log.lock().unwrap().push((q["axis"].clone(), q["from"].clone(), q["to"].clone(), rows.len()));
                Json(json!({"rt_cd":"0", "output2":rows}))
            }
        }),
    );
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let mut p = BrokerProvider { http: provider::PAGE_HTTP.clone(), calendar: None,
        gateway: format!("http://{}", listener.local_addr().unwrap()),
        coordinator: None, deadline: None };
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let mut r = request("D");
    r.key.axis = "UN".into(); r.key.session = "UN".into();
    r.to = "2026-10-27".parse().unwrap();
    r.from = "2026-10-23".parse().unwrap();
    r.as_of = "2026-10-27T12:00:00Z".parse().unwrap();
    // A sidebar has already saved a short tail, then the main chart widens
    // the range and observes a changed overlap. No old-price row may survive.
    assert_eq!(read(root.root(), &r, &mut p).await.unwrap().provider_calls, 1);
    r.from = "2025-03-06".parse().unwrap();
    price.store(200, Ordering::SeqCst);
    request_log.lock().unwrap().clear();
    let start = Instant::now();
    let replacement = read(root.root(), &r, &mut p).await.unwrap();
    let replacement_ms = start.elapsed().as_millis();
    let pages = request_log.lock().unwrap().clone();
    let start = Instant::now();
    let warm = read(root.root(), &r, &mut p).await.unwrap();
    let warm_ms = start.elapsed().as_millis();
    // Independent cold coordinate, same official response and requested range.
    r.key.symbol = "000660".into();
    let start = Instant::now();
    let cold = read(root.root(), &r, &mut p).await.unwrap();
    let cold_ms = start.elapsed().as_millis();
    println!("LIVE5 daily fixed_page_ms=250 replacement_calls={} replacement_ms={} warm_calls={} warm_ms={} cold_calls={} cold_ms={} rows={} pages={:?}",
        replacement.provider_calls, replacement_ms, warm.provider_calls, warm_ms,
        cold.provider_calls, cold_ms, cold.bars.len(), pages);
    server.abort();
    assert!(replacement.discarded && replacement.verified);
    assert_eq!(replacement.health, Health::Healthy);
    let expected_rows = (0..=600).filter(|offset|
        (r.from + chrono::Duration::days(*offset)).weekday().num_days_from_monday() < 5
    ).count();
    for response in [&replacement, &warm, &cold] {
        assert_eq!(response.bars.len(), expected_rows);
        assert!(response.bars.iter().all(|b| b.candle.close == 200.0));
    }
    assert!(pages.iter().all(|page| page.0 == "UN"));
    assert_eq!(replacement.provider_calls, 5, "already complete fresh replacement must be reused");
    assert_eq!(cold.provider_calls, 5, "100-row pages must cover the full 601 calendar days");
    assert_eq!(warm.provider_calls, 1);
    assert!(replacement_ms < 4000 && cold_ms < 4000 && warm_ms < 1000);
}
