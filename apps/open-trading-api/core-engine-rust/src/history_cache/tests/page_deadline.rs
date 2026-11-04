use super::*;
use axum::{
    extract::Query,
    http::{HeaderMap, StatusCode},
    response::IntoResponse,
    routing::get,
    Router,
};
use serde_json::json;
use std::time::Duration;

const HEADER: &str = "X-MTD-History-Page-Deadline-Ms";

#[tokio::test]
async fn w9_daily_page_18_seconds_reaches_past_old_15_second_cap() {
    let (tx, mut rx) = tokio::sync::mpsc::unbounded_channel();
    let release = Arc::new(tokio::sync::Notify::new());
    let ready = release.clone();
    let app = Router::new().route("/internal/candle-ingestion/history-cache/:symbol", get(
        move |headers: HeaderMap| {
            tx.send(headers[HEADER].to_str().unwrap().parse::<i64>().unwrap()).unwrap();
            let ready = ready.clone();
            async move {
                ready.notified().await;
                Json(json!({"rt_cd":"0", "output2":[{"stck_bsop_date":"20261002",
                    "stck_oprc":100,"stck_hgpr":101,"stck_lwpr":99,"stck_clpr":100,"acml_vol":10}]}))
            }
        }));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let mut p = BrokerProvider {
        http: provider::PAGE_HTTP.clone(),
        calendar: None,
        gateway: format!("http://{}", listener.local_addr().unwrap()),
        coordinator: None,
        deadline: None,
    };
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    // Keep the paused runtime runnable while the localhost socket settles, so
    // automatic clock advancement cannot consume a timeout before I/O arrives.
    let awake = tokio::spawn(async {
        loop {
            tokio::task::yield_now().await;
        }
    });
    tokio::time::pause();
    let started = Utc::now().timestamp_millis();
    let work = tokio::spawn(async move {
        let mut r = request("D");
        r.from = r.to;
        let mut calls = 0;
        let batch = p.fetch(&r, &mut calls).await.unwrap();
        (batch, calls)
    });
    let deadline = rx.recv().await.unwrap();
    assert!((17_900..=18_100).contains(&(deadline - started)));
    tokio::time::advance(Duration::from_secs(16)).await;
    for _ in 0..20 {
        tokio::task::yield_now().await;
    }
    assert!(
        !work.is_finished(),
        "D must still be waiting after the old 15s cap"
    );
    release.notify_one();
    let (batch, calls) = work.await.unwrap();
    assert_eq!(calls, 1);
    assert_eq!(batch.bars.len(), 1);
    awake.abort();
    server.abort();
}

#[tokio::test]
async fn w9_consumer_bound_daily_expiry_saves_progress_and_resumes() {
    consumer_daily_expiry_saves_progress_and_resumes(false).await;
}

#[tokio::test]
async fn w9_consumer_local_timeout_saves_progress_and_resumes() {
    consumer_daily_expiry_saves_progress_and_resumes(true).await;
}

async fn consumer_daily_expiry_saves_progress_and_resumes(local_timeout: bool) {
    let root = FixtureRoot::new();
    let mut r = request("D");
    r.key.symbol = "0001".into();
    r.min_bars = 1;
    // Index settlement is same-day: Saturday's newest required Closed bar is
    // Friday 10/02, matching this range. Stock fixtures use Monday 20:10 instead.
    r.as_of = "2026-10-03T00:00:00Z".parse().unwrap();
    let dates: Vec<_> = expected(root.root(), &r)
        .unwrap()
        .into_iter()
        .map(|e| e.date)
        .collect();
    let mode = Arc::new(AtomicUsize::new(0));
    let state = mode.clone();
    let app = Router::new().route("/internal/candle-ingestion/history-cache/:symbol", get(
        move |headers: HeaderMap, Query(q): Query<std::collections::HashMap<String, String>>| {
            let state = state.clone();
            let from = NaiveDate::parse_from_str(&q["from"], "%Y%m%d").unwrap();
            let to = NaiveDate::parse_from_str(&q["to"], "%Y%m%d").unwrap();
            let rows: Vec<_> = dates.iter().rev().filter(|d| **d >= from && **d <= to).take(2)
                .map(|d| json!({"stck_bsop_date":d.format("%Y%m%d").to_string(),
                    "bstp_nmix_oprc":100,"bstp_nmix_hgpr":101,"bstp_nmix_lwpr":99,"bstp_nmix_prpr":100,"acml_vol":10})).collect();
            async move {
                let deadline = headers[HEADER].to_str().unwrap().to_string();
                let current = state.load(Ordering::SeqCst);
                if current == 2 { return (StatusCode::REQUEST_TIMEOUT, Json(json!({"message":"unrelated timeout"}))).into_response(); }
                if current == 3 { return (StatusCode::REQUEST_TIMEOUT, [(HEADER, deadline)], Json(json!({"message":"history_page_expired"}))).into_response(); }
                if q["to"] == "20260930" && state.compare_exchange(0, 1, Ordering::SeqCst, Ordering::SeqCst).is_ok() {
                    let ms = deadline.parse::<i64>().unwrap();
                    if local_timeout {
                        // RV-B1: no headers arrive; resume this current-thread
                        // executor 50ms after both local timers become ready.
                        std::thread::sleep(Duration::from_millis((ms - Utc::now().timestamp_millis()).max(0) as u64 + 50));
                        std::future::pending::<()>().await;
                        unreachable!();
                    }
                    tokio::time::sleep(Duration::from_millis((ms - 250 - Utc::now().timestamp_millis()).max(0) as u64)).await;
                    // Wire body after the real gateway error middleware. Core
                    // must retain progress without relying on display wording.
                    return (StatusCode::REQUEST_TIMEOUT, [(HEADER, deadline)], Json(json!({"code":"history_page_expired", "message":"조회 시간 종료", "details":null}))).into_response();
                }
                Json(json!({"rt_cd":"0", "output2":rows})).into_response()
            }
        }));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let server_addr = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    // Arm on actual provider entry rather than charging fixture calendar setup
    // against the short test budget. Production still supplies the caller's deadline.
    struct Arm {
        provider: BrokerProvider,
        first: bool,
    }
    impl Provider for Arm {
        async fn fetch(
            &mut self,
            r: &Request,
            calls: &mut usize,
        ) -> std::result::Result<Batch, Failure> {
            if self.first {
                self.provider.deadline =
                    Some(tokio::time::Instant::now() + Duration::from_millis(700));
                self.first = false;
            }
            self.provider.fetch(r, calls).await
        }
    }
    let mut p = Arm {
        provider: BrokerProvider {
            http: provider::PAGE_HTTP.clone(),
            calendar: None,
            gateway: server_addr,
            coordinator: None,
            deadline: None,
        },
        first: true,
    };
    let partial = read_for_consumer(root.root(), &r, &mut p, true)
        .await
        .unwrap();
    assert_eq!(partial.provider_calls, 2);
    assert_eq!(
        partial.reason.as_deref(),
        Some("history_backfill_in_progress")
    );
    assert!(!partial.verified && partial.block_new_buy);
    let saved = load(&root.path(&r.key), &r.key).unwrap().unwrap();
    assert_eq!(saved.pending_before, Some("2026-09-30".parse().unwrap()));
    assert_eq!(saved.bars.len(), 2);
    assert!(saved
        .bars
        .iter()
        .all(|bar| provider::bar_date(&r.key, bar.ts).unwrap() > saved.pending_before.unwrap()));
    p.provider.deadline = None;
    let resumed = read_for_consumer(root.root(), &r, &mut p, true)
        .await
        .unwrap();
    println!(
        "W9 resume health={:?} reason={:?} calls={} bars={:?} continuity={:?} required={:?}",
        resumed.health,
        resumed.reason,
        resumed.provider_calls,
        resumed.bars.iter().map(|b| b.candle.ts).collect::<Vec<_>>(),
        resumed.continuity,
        resumed.last_required_closed_ts
    );
    assert_eq!(resumed.health, Health::Healthy);
    assert!(resumed.verified && !resumed.block_new_buy);
    assert_eq!(resumed.bars.len(), 5);
    assert_eq!(
        load(&root.path(&r.key), &r.key)
            .unwrap()
            .unwrap()
            .pending_before,
        None
    );

    // Unrelated 408 and a page-cap expiry are failures, not partial success.
    for (failure_mode, consumer) in [(2, true), (3, false)] {
        mode.store(failure_mode, Ordering::SeqCst);
        p.provider.deadline =
            consumer.then(|| tokio::time::Instant::now() + Duration::from_millis(700));
        let failure = p.provider.fetch(&r, &mut 0).await.err().unwrap();
        assert_eq!(failure.health, Health::QueryFailed);
    }
    server.abort();
}
