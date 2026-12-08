//! WTS #112: an unsettled daily row is not an overlap anchor.
//!
//! During the session the provider keeps changing the forming row's close and
//! volume. Selecting it as an anchor made every read look like a rollback or
//! rights change, so the whole multi-page snapshot was discarded and refetched
//! (`1 tail + 5 full = 6` calls). The cache row written intraday has the same
//! problem after the close until its receipt is at or past settlement.
use super::*;
use axum::{extract::Query, routing::get, Router};
use serde_json::json;
use std::collections::{HashMap, HashSet};

fn last() -> NaiveDate {
    NaiveDate::from_ymd_opt(2026, 11, 30).unwrap()
}
fn prior() -> NaiveDate {
    NaiveDate::from_ymd_opt(2026, 11, 27).unwrap()
}
fn midnight(d: NaiveDate) -> i64 {
    d.and_hms_opt(0, 0, 0).unwrap().and_utc().timestamp()
}
fn weekdays(from: NaiveDate, to: NaiveDate) -> Vec<NaiveDate> {
    let mut out = Vec::new();
    let mut day = from;
    while day <= to {
        if day.weekday().num_days_from_monday() < 5 {
            out.push(day);
        }
        day = day.succ_opt().unwrap();
    }
    out
}

// 2025-04-16..2026-11-30 is a multi-page daily window (100-row KIS pages).
fn daily_request(as_of: &str) -> Request {
    let mut r = request("D");
    r.from = "2025-04-16".parse().unwrap();
    r.to = last();
    r.as_of = as_of.parse().unwrap();
    r.min_bars = 1;
    r
}

// Saved by a session-hour read: the newest row is the forming snapshot, all
// older rows were received after their own settlement.
fn save_intraday_window(root: &FixtureRoot, r: &Request) {
    let days = weekdays(r.from, r.to);
    let settled: DateTime<Utc> = "2026-11-28T00:00:00Z".parse().unwrap();
    let intraday: DateTime<Utc> = "2026-11-30T00:30:00Z".parse().unwrap();
    let today = *days.last().unwrap();
    save(
        root.path(&r.key).parent().unwrap(),
        &root.path(&r.key),
        &Saved {
            key: r.key.clone(),
            bars: days.iter().map(|d| candle(midnight(*d), 100.0)).collect(),
            pending_before: None,
            covered_from: Some(r.from),
            first_supplied_ts: Some(midnight(days[0])),
            krx_finality_version: 2,
            received_at: days
                .iter()
                .map(|d| (midnight(*d), if *d == today { intraday } else { settled }))
                .collect(),
        },
    )
    .unwrap();
}

type Prices = Arc<std::sync::Mutex<HashMap<NaiveDate, f64>>>;
type Rights = Arc<std::sync::Mutex<HashSet<NaiveDate>>>;
type Ranges = Arc<std::sync::Mutex<Vec<(NaiveDate, NaiveDate)>>>;

async fn daily_source(
    prices: Prices,
    rights: Rights,
) -> (BrokerProvider, tokio::task::JoinHandle<()>, Ranges) {
    let ranges: Ranges = Ranges::default();
    let log = ranges.clone();
    let app = Router::new().route(
        "/internal/candle-ingestion/history-cache/:symbol",
        get(move |Query(q): Query<HashMap<String, String>>| {
            let prices = prices.clone();
            let rights = rights.clone();
            let log = log.clone();
            async move {
                let from = NaiveDate::parse_from_str(&q["from"], "%Y%m%d").unwrap();
                let to = NaiveDate::parse_from_str(&q["to"], "%Y%m%d").unwrap();
                log.lock().unwrap().push((from, to));
                let mut day = to;
                let mut rows = Vec::new();
                while day >= from && rows.len() < 100 {
                    if day.weekday().num_days_from_monday() < 5 {
                        let close = prices.lock().unwrap().get(&day).copied().unwrap_or(100.0);
                        let flag = if rights.lock().unwrap().contains(&day) { "1" } else { "00" };
                        rows.push(json!({
                            "stck_bsop_date": day.format("%Y%m%d").to_string(),
                            "stck_oprc": close, "stck_hgpr": close + 1.0,
                            "stck_lwpr": close - 1.0, "stck_clpr": close,
                            "acml_vol": 10, "flng_cls_code": flag,
                        }));
                    }
                    day = day.pred_opt().unwrap();
                }
                Json(json!({"rt_cd":"0", "output2":rows}))
            }
        }),
    );
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let provider = BrokerProvider {
        http: provider::PAGE_HTTP.clone(),
        gateway: format!("http://{}", listener.local_addr().unwrap()),
        coordinator: None,
        deadline: None,
    };
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    (provider, server, ranges)
}

#[tokio::test]
async fn forming_daily_row_is_not_an_overlap_anchor() {
    let root = FixtureRoot::new();
    let r = daily_request("2026-11-30T01:00:00Z");
    save_intraday_window(&root, &r);
    let days = weekdays(r.from, r.to);
    let prices: Prices = Arc::new(std::sync::Mutex::new([(last(), 105.0)].into()));
    let (mut p, server, ranges) = daily_source(prices, Rights::default()).await;
    let response = read(root.root(), &r, &mut p).await.unwrap();
    server.abort();
    // The forming row may change every request, but only the tail overlaps.
    assert!(!response.discarded && response.verified,
        "discarded={} calls={} reason={:?}", response.discarded, response.provider_calls, response.reason);
    assert_eq!(response.health, Health::Healthy);
    assert_eq!(response.provider_calls, 1);
    let ranges = ranges.lock().unwrap().clone();
    assert_eq!(ranges.len(), 1);
    assert!(ranges[0].0 > r.from, "tail query restarted the full window");
    assert_eq!(response.bars.len(), days.len());
    assert_eq!(response.bars.last().unwrap().candle.close, 105.0);
    assert_eq!(response.bars.last().unwrap().state, PeriodState::Forming);
    assert!(response.bars[..days.len() - 1].iter().all(|b| b.candle.close == 100.0));
    let saved = load(&root.path(&r.key), &r.key).unwrap().unwrap();
    assert_eq!(saved.bars.len(), days.len());
    assert_eq!(saved.bars.last().unwrap().close, 105.0);
    assert_eq!(saved.bars[0].close, 100.0);
}

#[tokio::test]
async fn intraday_saved_daily_row_promotes_after_close_without_discard() {
    let root = FixtureRoot::new();
    // 2026-12-01 00:00Z is past the 2026-11-30 21:00Z settlement.
    let r = daily_request("2026-12-01T00:00:00Z");
    save_intraday_window(&root, &r);
    let days = weekdays(r.from, r.to);
    let prices: Prices = Arc::new(std::sync::Mutex::new([(last(), 110.0)].into()));
    let (mut p, server, _) = daily_source(prices, Rights::default()).await;
    let response = read(root.root(), &r, &mut p).await.unwrap();
    server.abort();
    assert!(!response.discarded && response.verified,
        "discarded={} calls={} reason={:?}", response.discarded, response.provider_calls, response.reason);
    assert_eq!(response.health, Health::Healthy);
    assert_eq!(response.provider_calls, 1);
    assert_eq!(response.bars.len(), days.len());
    assert_eq!(response.bars.last().unwrap().candle.close, 110.0);
    // The promoted row used a fresh post-settlement provider receipt.
    assert_eq!(response.bars.last().unwrap().state, PeriodState::Closed);
    let saved = load(&root.path(&r.key), &r.key).unwrap().unwrap();
    assert_eq!(saved.bars.len(), days.len());
    assert_eq!(saved.bars.last().unwrap().close, 110.0);
}

#[tokio::test]
async fn settled_anchor_change_or_rights_still_discards_and_refetches() {
    for rights_change in [false, true] {
        let root = FixtureRoot::new();
        let r = daily_request("2026-11-30T01:00:00Z");
        save_intraday_window(&root, &r);
        let days = weekdays(r.from, r.to);
        let mut prices: HashMap<NaiveDate, f64> = HashMap::new();
        let mut rights: HashSet<NaiveDate> = HashSet::new();
        if rights_change {
            rights.insert(prior());
        } else {
            prices.insert(prior(), 120.0);
        }
        let (mut p, server, ranges) = daily_source(
            Arc::new(std::sync::Mutex::new(prices)),
            Arc::new(std::sync::Mutex::new(rights)),
        )
        .await;
        let response = read(root.root(), &r, &mut p).await.unwrap();
        server.abort();
        let pages = days.len().div_ceil(100);
        assert!(response.discarded && response.verified, "rights={rights_change}");
        assert_eq!(response.health, Health::Healthy);
        // The prior settled row is still immutable: no partial tail adoption.
        assert_eq!(response.provider_calls, 1 + pages);
        let ranges = ranges.lock().unwrap().clone();
        // The tail page plus a walk from the requested window start.
        assert_eq!(ranges.len(), 1 + pages);
        assert_eq!(ranges[1].0, r.from);
        assert_eq!(response.bars.len(), days.len());
        let saved = load(&root.path(&r.key), &r.key).unwrap().unwrap();
        assert_eq!(saved.bars.len(), days.len());
        let stored = saved.bars.iter().find(|c| c.ts == midnight(prior())).unwrap();
        assert_eq!(stored.close, if rights_change { 100.0 } else { 120.0 });
    }
}
