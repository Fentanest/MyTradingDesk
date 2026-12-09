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
    let mut p = BrokerProvider { http: provider::PAGE_HTTP.clone(),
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
    // 논리 단언은 위에서 차단으로 끝났다. 아래 세 벽시계 상한은 부하에 흔들리는
    // 비차단 기록이다(2026-11-04 사용자 결정, BT #47 S1/S4).
    let test = "live5_daily_full_window_does_not_fetch_the_same_replacement_twice";
    crate::test_latency::record_latency_budget(test, "replacement_ms", replacement_ms, 4000);
    crate::test_latency::record_latency_budget(test, "cold_ms", cold_ms, 4000);
    crate::test_latency::record_latency_budget(test, "warm_ms", warm_ms, 1000);
}

#[tokio::test]
async fn w9_index_daily_heals_capped_gaps_and_keeps_tail_mismatch_refetch() {
    use crate::candle_expectations::CalendarState;
    let root = FixtureRoot::new();
    let mut r = request("D");
    r.key.symbol = "0001".into();
    r.from = "2025-11-02".parse().unwrap();
    r.to = "2026-11-02".parse().unwrap();
    r.as_of = "2026-11-01T16:00:00Z".parse().unwrap();
    r.min_bars = 1;
    // Fixed calendar fixture with explicit holidays. No runtime calendar
    // or production cache is needed to reproduce the 243/205-row counterexample.
    let holidays = ["20260924", "20260925", "20251225", "20251231", "20260101",
        "20260216", "20260217", "20260218", "20260302", "20260501", "20260505",
        "20260525", "20260603", "20260717", "20260817", "20261005", "20261009"];
    let mut entries = Vec::new();
    let mut day = r.from;
    while day <= r.to {
        let closed = day.weekday().num_days_from_monday() >= 5
            || holidays.contains(&day.format("%Y%m%d").to_string().as_str());
        entries.push(if closed {
            crate::candle_expectations::tests::entry("kr", "krx", day, CalendarState::ConfirmedClosed)
        } else {
            crate::candle_expectations::tests::ordinary("kr", "krx", day)
        });
        day = day.succ_opt().unwrap();
    }
    crate::wts_calendar::write_fixture(&root.root, entries);
    let dates: Vec<_> = expected(root.root(), &r).unwrap().into_iter()
        .filter(|e| e.state == PeriodState::Closed).map(|e| e.date).collect();
    assert_eq!(dates.len(), 243);
    let mut old = full(root.root(), &r);
    old.bars.clear();
    let mut end = r.to;
    loop {
        let start = r.from.max(end - chrono::Duration::days(89));
        for date in dates.iter().rev().filter(|date| **date >= start && **date <= end).take(50) {
            let ts = date.and_hms_opt(0, 0, 0).unwrap().and_utc().timestamp();
            old.bars.insert(ts, candle(ts, 100.0));
        }
        if start == r.from { break; }
        end = start.pred_opt().unwrap();
    }
    assert_eq!(old.bars.len(), 205);
    let seeded = read(root.root(), &r, &mut Fixture::new(vec![Ok(old)])).await.unwrap();
    assert_eq!(seeded.bars.len(), 205);
    assert!(seeded.continuity.iter().all(|s| s.state == Health::Healthy));

    let price = Arc::new(AtomicUsize::new(200));
    let source_price = price.clone();
    let source_dates = dates.clone();
    let app = Router::new().route("/internal/candle-ingestion/history-cache/:symbol",
        get(move |Query(q): Query<std::collections::HashMap<String, String>>| {
            let price = source_price.load(Ordering::SeqCst);
            let from = NaiveDate::parse_from_str(&q["from"], "%Y%m%d").unwrap();
            let to = NaiveDate::parse_from_str(&q["to"], "%Y%m%d").unwrap();
            let rows: Vec<_> = source_dates.iter().rev()
                .filter(|date| **date >= from && **date <= to).take(50)
                .map(|date| json!({"stck_bsop_date":date.format("%Y%m%d").to_string(),
                    "bstp_nmix_oprc":price, "bstp_nmix_hgpr":price+1,
                    "bstp_nmix_lwpr":price-1, "bstp_nmix_prpr":price, "acml_vol":10})).collect();
            async move { Json(json!({"rt_cd":"0", "output2":rows})) }
        }));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let mut p = BrokerProvider { http: provider::PAGE_HTTP.clone(),
        gateway: format!("http://{}", listener.local_addr().unwrap()), coordinator: None, deadline: None };
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let healed = read(root.root(), &r, &mut p).await.unwrap();
    assert!(healed.discarded && healed.verified);
    assert_eq!(healed.health, Health::Healthy);
    assert_eq!(healed.provider_calls, 7, "one tail overlap page plus five capped pages and the leading closed Sunday");
    assert_eq!(healed.bars.len(), 243);
    assert!(healed.bars.iter().all(|b| b.candle.close == 200.0));
    let warm = read(root.root(), &r, &mut p).await.unwrap();
    assert_eq!(warm.health, Health::Healthy);
    assert_eq!(warm.provider_calls, 1, "a covered daily prefix fetches only the tail overlap");
    price.store(300, Ordering::SeqCst);
    let changed = read(root.root(), &r, &mut p).await.unwrap();
    assert_eq!(changed.provider_calls, 7, "a changed tail still needs a complete replacement");
    assert!(changed.discarded && changed.verified);
    assert_eq!(changed.bars.len(), 243);
    assert!(changed.bars.iter().all(|b| b.candle.close == 300.0));
    server.abort();
}

fn index_daily_request(market: &str) -> Request {
    let mut r = request("D");
    r.from = "2025-11-02".parse().unwrap();
    r.to = "2026-11-02".parse().unwrap();
    r.as_of = "2026-11-03T12:00:00Z".parse().unwrap();
    r.min_bars = 1;
    if market == "kr" {
        r.key.symbol = "0001".into();
        r.key.axis = "J".into();
        r.key.session = "J".into();
    } else {
        r.key.market = "us".into();
        r.key.axis = "SPI".into();
        r.key.symbol = "SPI@SPX".into();
        r.key.session = "regular".into();
    }
    r
}

// 9d613058 regression: the removed calendar approval loop had made covered_from
// a KR-stock-only proof. Every completed daily segment proves the same shared
// prefix for domestic and overseas indices, while the decd56c2 protections
// (one full read for old snapshots, no unfinished proof, prefix re-read) stay.
#[tokio::test]
async fn daily_prefix_covered_is_shared_by_stock_and_overseas_index() {
    for market in ["kr", "us"] {
        let root = FixtureRoot::new();
        let r = index_daily_request(market);
        let all = full(root.root(), &r);
        assert!(all.bars.len() > 200, "{market}: fixture calendar");
        let recent: Vec<_> = all.bars.values().rev().take(5).rev().copied().collect();
        // (a) A legacy snapshot without the proof re-reads the whole range once.
        save(&root.root.join("history-cache"), &root.path(&r.key), &Saved {
            key: r.key.clone(), bars: recent, pending_before: None, covered_from: None,
            first_supplied_ts: None, krx_finality_version: 0, received_at: BTreeMap::new(),
        }).unwrap();
        let mut p = Fixture::new(vec![Ok(all.clone())]);
        let seeded = read(root.root(), &r, &mut p).await.unwrap();
        assert_eq!(seeded.provider_calls, 1, "{market}: legacy snapshot needs one full read");
        assert_eq!(p.requests[0].from, r.from);
        assert_eq!(load(&root.path(&r.key), &r.key).unwrap().unwrap().covered_from, Some(r.from));

        // (b) A completed daily prefix fetches only the tail overlap.
        let mut p = Fixture::new(vec![Ok(all.clone())]);
        let warm = read(root.root(), &r, &mut p).await.unwrap();
        assert_eq!(warm.health, Health::Healthy);
        assert_eq!(warm.provider_calls, 1, "{market}: warm covered daily cache");
        assert!(p.requests[0].from > r.from);
        assert_eq!(load(&root.path(&r.key), &r.key).unwrap().unwrap().covered_from, Some(r.from));

        // (d) Widening before the proven prefix re-reads it and updates the proof.
        let mut older = r.clone();
        older.from = "2025-09-01".parse().unwrap();
        let mut p = Fixture::new(vec![Ok(full(root.root(), &older))]);
        let widened = read(root.root(), &older, &mut p).await.unwrap();
        assert_eq!(widened.health, Health::Healthy);
        assert_eq!(widened.provider_calls, 1, "{market}: prefix window read once");
        assert_eq!(p.requests[0].from, older.from);
        assert_eq!(load(&root.path(&r.key), &r.key).unwrap().unwrap().covered_from, Some(older.from));

        // (c) Unfinished pages must not record or extend the prefix proof.
        let mut pending = r.clone();
        pending.from = "2025-06-01".parse().unwrap();
        let mut partial = full(root.root(), &pending);
        partial.pending_before = Some("2025-07-31".parse().unwrap());
        let mut p = Fixture::new(vec![Ok(partial)]);
        let unfinished = read(root.root(), &pending, &mut p).await.unwrap();
        assert!(!unfinished.verified, "{market}: pending page is unverified");
        assert_eq!(load(&root.path(&r.key), &r.key).unwrap().unwrap().covered_from, Some(older.from),
            "{market}: pending page must not extend covered_from");
        let mut p = Fixture::new(vec![Ok(full(root.root(), &pending)), Ok(full(root.root(), &pending))]);
        let recovered = read(root.root(), &pending, &mut p).await.unwrap();
        assert_eq!(recovered.health, Health::Healthy);
        assert_eq!(recovered.provider_calls, 2, "{market}: pending prefix is repaired");
        assert!(p.requests.iter().any(|q| q.from == pending.from));

        let mut failed = pending.clone();
        failed.from = "2025-03-01".parse().unwrap();
        let mut broken = full(root.root(), &failed);
        broken.failure = Some(Failure { health: Health::QueryFailed, reason: "fixture_failure" });
        let mut p = Fixture::new(vec![Ok(broken)]);
        read(root.root(), &failed, &mut p).await.unwrap();
        assert_eq!(load(&root.path(&r.key), &r.key).unwrap().unwrap().covered_from, Some(older.from),
            "{market}: failed page must not extend covered_from");
        let mut p = Fixture::new(vec![Ok(full(root.root(), &failed))]);
        let retried = read(root.root(), &failed, &mut p).await.unwrap();
        assert_eq!(retried.health, Health::Healthy);
        assert_eq!(p.requests[0].from, failed.from, "{market}: failed proof needs a full re-read");
        assert_eq!(load(&root.path(&r.key), &r.key).unwrap().unwrap().covered_from, Some(failed.from));
    }
}
