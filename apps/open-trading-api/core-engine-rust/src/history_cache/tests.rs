use super::provider::{Batch, BrokerProvider, Failure, Provider};
use super::*;
use chrono::Datelike;
use std::collections::VecDeque;
use std::sync::atomic::{AtomicUsize, Ordering};
static NEXT: AtomicUsize = AtomicUsize::new(0);
mod daily_latency;
mod golden;
mod structure;
mod kr_daily_finality;
mod daily_anchor;
mod page_deadline;
mod minute_resume;
mod first_minute;
mod first502;
mod first502_r2;
mod degate;
mod observation_clock;
mod us_daily_settlement;
mod after_window_read;
mod provider_received;
mod index_board;
mod w125_piece2;
mod w125_piece3;

#[tokio::test]
async fn live2_f3_period_window_keeps_two_anchors_and_real_gaps() {
    use axum::{extract::Query, routing::get, Router};
    use serde_json::json;
    let root = FixtureRoot::new();
    for (tf, dates, from, to, as_of, narrow) in [
        ("M", vec!["20260529", "20260630", "20260731", "20260831"],
            "2026-05-01", "2026-08-31", "2026-09-01T11:10:00Z", "2026-08-01"),
        ("Y", vec!["20241231", "20251231", "20261026"],
            "2024-01-01", "2026-10-26", "2026-10-26T12:00:00Z", "2025-01-01"),
    ] {
        let omitted = Arc::new(std::sync::Mutex::new(String::new()));
        let omit = omitted.clone();
        // KIS raw probes omit the first window bucket. A physical period-end
        // anchor used directly as FROM therefore cannot verify that anchor.
        let app = Router::new().route(
            "/internal/candle-ingestion/history-cache/:symbol",
            get(move |Query(q): Query<std::collections::HashMap<String, String>>| {
                let omit = omit.lock().unwrap().clone();
                let tf = crate::candle_expectations::Timeframe::parse(tf).unwrap();
                let start = NaiveDate::parse_from_str(&q["from"], "%Y%m%d").unwrap();
                let first_end = tf.bounds(start).unwrap().1.format("%Y%m%d").to_string();
                let rows: Vec<_> = dates.iter().filter(|d|
                    **d > first_end.as_str() && **d <= q["to"].as_str() && **d != omit
                ).map(|d| json!({"stck_bsop_date":d, "stck_oprc":"100",
                    "stck_hgpr":"101", "stck_lwpr":"99", "stck_clpr":"100",
                    "acml_vol":"10", "flng_cls_code":"00"})).collect();
                async move { Json(json!({"rt_cd":"0", "output2":rows})) }
            }),
        );
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let mut p = BrokerProvider { http: provider::PAGE_HTTP.clone(),
            gateway: format!("http://{}", listener.local_addr().unwrap()),
            coordinator: None, deadline: None };
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
        let mut r = request(tf);
        r.from = from.parse().unwrap(); r.to = to.parse().unwrap();
        r.as_of = as_of.parse().unwrap(); r.min_bars = 1;
        let cold = read(root.root(), &r, &mut p).await.unwrap();
        assert_eq!(cold.health, Health::Healthy, "{tf}: {:?}", cold.reason);
        assert_eq!(cold.bars.len(), if tf == "M" { 4 } else { 3 });
        r.from = narrow.parse().unwrap();
        for _ in 0..2 {
            let warm = read(root.root(), &r, &mut p).await.unwrap();
            assert_eq!(warm.health, Health::Healthy, "{tf}: {:?}", warm.reason);
            assert_eq!(warm.provider_calls, 1);
            assert!(!warm.discarded && warm.verified);
            assert_eq!(warm.bars.len(), if tf == "M" { 1 } else { 2 });
        }
        if tf == "M" {
            *omitted.lock().unwrap() = "20260731".into();
            let absent = read(root.root(), &r, &mut p).await.unwrap();
            assert_eq!(absent.reason.as_deref(), Some("overlap_verification_unavailable"));
            assert!(!absent.verified);
            // Wider transport does not suppress a genuinely missing inner month.
            *omitted.lock().unwrap() = "20260630".into();
            r.key.symbol = "000660".into(); r.from = from.parse().unwrap();
            let gap = read(root.root(), &r, &mut p).await.unwrap();
            assert_eq!(gap.health, Health::Healthy);
            assert_eq!(gap.bars.len(), 3);
            assert!(gap.continuity.iter().all(|c| c.state == Health::Healthy));
        }
        server.abort();
    }
}

#[tokio::test]
async fn live2_kis_opening_cursor_repeat_ends_without_hiding_conflicts() {
    use axum::{extract::Query, routing::get, Router};
    use serde_json::json;
    // Raw fields from LIVE2's 2026-10-26 Samsung page. KIS returns the
    // opening row again for 08:59:59 rather than returning an empty array.
    for conflict in [false, true] {
        let app = Router::new().route(
            "/internal/candle-ingestion/history-cache/:symbol",
            get(move |Query(q): Query<std::collections::HashMap<String, String>>| async move {
                Json(json!({"rt_cd":"0", "output2":[{
                    "stck_bsop_date":"20261026", "stck_cntg_hour":"090000",
                    "stck_oprc":"213500", "stck_hgpr":"214000", "stck_lwpr":"212000",
                    "stck_prpr": if conflict && q["time"] == "085959" { "213000" } else { "212500" },
                    "cntg_vol":"524667", "acml_tr_pbmn":"111982715250"
                }]}))
            }),
        );
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let mut p = BrokerProvider {
            http: provider::PAGE_HTTP.clone(),
            gateway: format!("http://{}", listener.local_addr().unwrap()),
            coordinator: None,
            deadline: None,
        };
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
        let mut r = request("1m");
        r.from = "2026-10-26".parse().unwrap();
        r.to = r.from;
        let mut calls = 0;
        let result = p.fetch(&r, &mut calls).await;
        assert_eq!(calls, 2);
        if conflict {
            assert_eq!(result.unwrap().failure.unwrap().reason, "provider_response_invalid");
        } else {
            let batch = result.unwrap();
            assert_eq!(batch.bars.len(), 1);
            assert_eq!(batch.bars.values().next().unwrap().close, 212500.0);
            assert!(batch.absences.is_empty());
        }
        server.abort();
    }
}

// Independent KIS-shaped timestamps: 79 rows on 10/20, latest 23 on 10/19.
// Calendar normalization removes the two closing-auction interior slots/day.
fn sw_p14_index_minutes(day: &str, first_slot: i64) -> Batch {
    use chrono::TimeZone;
    let start = chrono_tz::Asia::Seoul
        .with_ymd_and_hms(2026, 10, day.parse().unwrap(), 9, 0, 0)
        .unwrap().timestamp();
    Batch {
        bars: (first_slot..79).map(|i| {
            let ts = start + i * 300;
            (ts, candle(ts, 100.0))
        }).collect(),
        ..Batch::default()
    }
}

#[tokio::test]
async fn sw_p14_expired_index_window_starts_fresh_without_invented_days() {
    let root = FixtureRoot::new();
    let mut r = request("5m");
    r.key.symbol = "0001".into();
    r.key.adjusted = true;
    r.from = "2026-10-14".parse().unwrap();
    r.to = "2026-10-20".parse().unwrap();
    r.as_of = "2026-10-20T14:00:00Z".parse().unwrap();
    r.min_bars = 1;
    let mut old = sw_p14_index_minutes("13", 0);
    old.bars.retain(|ts, _| {
        let clock = DateTime::from_timestamp(*ts, 0).unwrap()
            .with_timezone(&chrono_tz::Asia::Seoul).format("%H%M").to_string();
        clock != "1520" && clock != "1525"
    });
    assert_eq!(old.bars.len(), 77);
    save(&root.root.join("history-cache"), &root.path(&r.key), &Saved {
        key: r.key.clone(), bars: old.bars.into_values().collect(), pending_before: None, covered_from: None, first_supplied_ts: None, krx_finality_version: 0, received_at: BTreeMap::new(),
    }).unwrap();
    let supply = || {
        let mut batch = sw_p14_index_minutes("20", 0);
        batch.bars.extend(sw_p14_index_minutes("19", 56).bars);
        assert_eq!(batch.bars.len(), 102);
        batch
    };
    let mut p = Fixture::new(vec![Ok(supply())]);
    let fresh = read(root.root(), &r, &mut p).await.unwrap();
    assert!(fresh.discarded && fresh.verified);
    assert_eq!(fresh.provider_calls, 1);
    assert_eq!(fresh.health, Health::Healthy);
    assert!(!fresh.block_new_buy && !fresh.block_additional_entry);
    assert_eq!(fresh.display_bars.len(), 102);
    let saved = load(&root.path(&r.key), &r.key).unwrap().unwrap();
    assert_eq!(saved.bars.len(), 102);
    assert!(saved.bars.iter().all(|c| provider::bar_date(&r.key, c.ts).unwrap() >= "2026-10-19".parse().unwrap()));
    for day in [14, 15, 16] {
        let missing: Vec<_> = fresh.continuity.iter().filter(|s|
            provider::bar_date(&r.key, s.ts).unwrap().day() == day).collect();
        assert!(missing.is_empty(), "no invented calendar rows");
    }
    // 10/17 is Saturday: no invented expected slot or candle on a closed day.
    assert!(fresh.continuity.iter().all(|s| provider::bar_date(&r.key, s.ts).unwrap().day() != 17));
    // Subsequent consumption also uses the actual provider rows.
    let mut p = Fixture::new(vec![Ok(supply())]);
    let automated = read_for_consumer(root.root(), &r, &mut p, true).await.unwrap();
    assert_eq!(automated.health, Health::Healthy);
    assert!(!automated.block_new_buy && !automated.block_additional_entry);
    // Normal control: the current day now validates against newly saved anchors.
    r.from = r.to;
    let mut p = Fixture::new(vec![Ok(supply())]);
    let same_day = read(root.root(), &r, &mut p).await.unwrap();
    assert!(!same_day.discarded && same_day.verified);
    assert_eq!(same_day.health, Health::Healthy);
    assert_eq!(same_day.bars.len(), 79);
    assert_eq!(same_day.display_bars.len(), 79);
    assert_eq!(same_day.provider_calls, 1);
    assert!(!same_day.block_new_buy);
}

fn l80_index_minute_window(start: i64) -> Batch {
    Batch {
        bars: (0..102).map(|minute| {
            let ts = start + minute * 60;
            (ts, candle(ts, 100.0))
        }).collect(),
        ..Batch::default()
    }
}

fn l80_index_minute_request() -> Request {
    let mut r = request("1m");
    r.key.symbol = "0001".into();
    r.key.adjusted = true;
    r.from = "2026-10-20".parse().unwrap();
    r.to = r.from;
    r.min_bars = 120;
    r
}

#[tokio::test]
async fn l80_index_minute_overlap_accumulates_closed_bars_for_watch_bot() {
    let root = FixtureRoot::new();
    let mut r = l80_index_minute_request();
    let open = r.from.and_hms_opt(0, 0, 0).unwrap().and_utc().timestamp(); // 09:00 KST
    let first = l80_index_minute_window(open);
    let second = l80_index_minute_window(open + 30 * 60);
    let mut p = Fixture::new(vec![Ok(first), Ok(second)]);
    r.as_of = DateTime::from_timestamp(open + 102 * 60, 0).unwrap();
    let first = read_for_consumer(root.root(), &r, &mut p, true).await.unwrap();
    assert_eq!(first.bars.len(), 102);

    r.as_of = DateTime::from_timestamp(open + 132 * 60, 0).unwrap();
    let out = read_for_consumer(root.root(), &r, &mut p, true).await.unwrap();
    let expected: Vec<_> = (0..132).map(|minute| candle(open + minute * 60, 100.0)).collect();
    assert_eq!(out.bars.iter().map(|b| b.candle).collect::<Vec<_>>(), expected);
    assert!(out.bars.iter().all(|b| b.state == PeriodState::Closed));
    assert_eq!(out.health, Health::Healthy);
    assert!(out.verified && !out.discarded && !out.block_new_buy && !out.block_additional_entry);
    assert_eq!(crate::watch_bot::history::entry_health(&out), Ok(()));
}

#[tokio::test]
async fn l80_index_minute_window_gap_blocks_watch_bot_entry() {
    let root = FixtureRoot::new();
    let mut r = l80_index_minute_request();
    let open = r.from.and_hms_opt(0, 0, 0).unwrap().and_utc().timestamp(); // 09:00 KST
    let new_start = open + 210 * 60; // 12:30 KST
    let second = l80_index_minute_window(new_start);
    let expected: Vec<_> = second.bars.values().copied().collect();
    let mut p = Fixture::new(vec![Ok(l80_index_minute_window(open)), Ok(second.clone()), Ok(second)]);
    r.as_of = DateTime::from_timestamp(open + 102 * 60, 0).unwrap();
    let first = read_for_consumer(root.root(), &r, &mut p, true).await.unwrap();
    assert_eq!(first.bars.len(), 102);

    r.as_of = DateTime::from_timestamp(new_start + 102 * 60, 0).unwrap();
    let out = read_for_consumer(root.root(), &r, &mut p, true).await.unwrap();
    assert_eq!(out.bars.iter().map(|b| b.candle).collect::<Vec<_>>(), expected);
    assert!(out.discarded && out.block_new_buy && out.block_additional_entry);
    assert_eq!((out.health, out.reason.as_deref()), (Health::Gap, Some("insufficient_closed_history")));
    assert_eq!(crate::watch_bot::history::entry_health(&out), Err("봉 부족(확보 102봉)".into()));

    let third = read_for_consumer(root.root(), &r, &mut p, true).await.unwrap();
    assert_eq!(
        (third.bars.len(), third.health, third.reason.as_deref()),
        (102, Health::Gap, Some("insufficient_closed_history")),
    );
    assert!(third.block_new_buy && third.block_additional_entry);
    assert_eq!(crate::watch_bot::history::entry_health(&third), Err("봉 부족(확보 102봉)".into()));
}

#[tokio::test]
async fn sw_p14_index_overlap_failure_preserves_received_rows() {
    let root = FixtureRoot::new();
    let mut r = request("5m");
    r.key.symbol = "0001".into();
    r.key.adjusted = true;
    r.from = "2026-10-20".parse().unwrap();
    r.to = r.from;
    r.as_of = "2026-10-20T14:00:00Z".parse().unwrap();
    r.min_bars = 1;
    let mut p = Fixture::new(vec![Ok(sw_p14_index_minutes("20", 0))]);
    assert_eq!(read(root.root(), &r, &mut p).await.unwrap().health, Health::Healthy);
    let saved = load(&root.path(&r.key), &r.key).unwrap().unwrap();
    let last = saved.bars.last().unwrap().ts;
    let mut missing = sw_p14_index_minutes("20", 0);
    missing.bars.remove(&last);
    let mut p = Fixture::new(vec![Ok(missing)]);
    let rejected = read(root.root(), &r, &mut p).await.unwrap();
    assert_eq!(rejected.reason.as_deref(), Some("overlap_verification_unavailable"));
    assert!(!rejected.verified && rejected.block_new_buy);
    assert_eq!(rejected.bars.iter().map(|b| b.candle).collect::<Vec<_>>(), saved.bars);
    assert_eq!(load(&root.path(&r.key), &r.key).unwrap().unwrap().bars, saved.bars);
    let mut changed = sw_p14_index_minutes("20", 0);
    changed.bars.insert(last, candle(last, 200.0));
    // Preserve mismatch discard + fresh refetch, including its failure semantics.
    let mut p = Fixture::new(vec![Ok(changed), Err(Failure {
        health: Health::QueryFailed, reason: "fixture_failure",
    })]);
    let rejected = read(root.root(), &r, &mut p).await.unwrap();
    assert!(rejected.discarded && !rejected.verified && rejected.block_new_buy);
    assert_eq!(rejected.bars.last().unwrap().candle.close, 200.0);
    assert_eq!(rejected.display_bars.iter().map(|b| b.candle).collect::<Vec<_>>(), rejected.bars.iter().map(|b| b.candle).collect::<Vec<_>>());
    assert_eq!(rejected.provider_calls, 2);
    assert_eq!(load(&root.path(&r.key), &r.key).unwrap().unwrap().bars, rejected.bars.iter().map(|b| b.candle).collect::<Vec<_>>());
}

#[test]
fn sw_p14_twenty_calendar_years_include_leap_days() {
    let mut r = request("Y");
    r.from = "2006-10-21".parse().unwrap();
    r.to = "2026-10-21".parse().unwrap();
    assert!((r.to - r.from).num_days() > 7300);
    assert!(r.validate().is_ok());
    r.to = "2026-10-22".parse().unwrap();
    assert!(r.validate().is_err());
}

#[tokio::test]
async fn sw_p14_closed_index_display_survives_overlap_failure_without_entry_eligibility() {
    let root = FixtureRoot::new();
    let mut r = request("5m");
    r.key.symbol = "0001".into();
    r.key.adjusted = true;
    r.from = r.to;
    r.min_bars = 1;
    r.as_of = "2026-10-02T14:00:00Z".parse().unwrap(); // 23:00 KST
    let mut p = Fixture::new(vec![Ok(full(root.root(), &r))]);
    let healthy = read(root.root(), &r, &mut p).await.unwrap();
    assert_eq!(healthy.health, Health::Healthy);
    assert!(!healthy.block_new_buy);
    let expected = healthy.bars.last().unwrap().candle.ts;
    for at in ["2026-10-02T14:00:00Z", "2026-10-02T15:01:00Z"] {
        r.as_of = at.parse().unwrap();
        let mut p = Fixture::new(vec![Ok(Batch::default())]);
        let last = read(root.root(), &r, &mut p).await.unwrap();
        assert_eq!(last.reason.as_deref(), Some("overlap_verification_unavailable"));
        assert_eq!(last.bars.iter().map(|b| b.candle).collect::<Vec<_>>(), healthy.bars.iter().map(|b| b.candle).collect::<Vec<_>>());
        assert!(!last.verified && last.block_new_buy && last.block_additional_entry);
        assert_eq!(last.display_bars.len(), healthy.bars.len());
        assert_eq!(last.display_bars.last().unwrap().candle.ts, expected);
    }
    let mut p = Fixture::new(vec![Ok(full(root.root(), &r))]);
    assert_eq!(read(root.root(), &r, &mut p).await.unwrap().health, Health::Healthy);
}

#[tokio::test]
async fn sw_p14_older_window_does_not_expand_to_newer_saved_anchor() {
    let root = FixtureRoot::new();
    let r = request("D");
    let mut p = Fixture::new(vec![Ok(full(root.root(), &r))]);
    assert_eq!(read(root.root(), &r, &mut p).await.unwrap().health, Health::Healthy);
    let mut older = r.clone();
    older.from = "2026-09-21".parse().unwrap();
    older.to = "2026-09-25".parse().unwrap();
    let mut p = Fixture::new(vec![Ok(full(root.root(), &older))]);
    let response = read(root.root(), &older, &mut p).await.unwrap();
    assert_eq!(p.requests[0].to, older.to);
    assert_eq!(response.bars.len(), 5);
    assert!(response.verified);
    assert!(!response.block_new_buy);
    assert_eq!(response.health, Health::Healthy); // actual requested history is sufficient
    assert!(response.bars.iter().all(|b| provider::bar_date(&r.key, b.candle.ts).unwrap() <= older.to));
}

// SPLIT-P3F-F1: the complete pre-split TA/context index universe.
#[test]
fn analysis_index_keys_use_exact_provider_coordinates() {
    let mut key = request("D").key;
    for symbol in ["0001", "1001", "2001"] {
        key.symbol = symbol.into();
        assert!(key.index());
        key.validate().unwrap();
    }
    key.market = "us".into();
    key.session = "regular".into();
    for symbol in ["SPI@SPX", "NAS@IXIC", "DJI@DJI", "USI@SOXX"] {
        key.symbol = symbol.into();
        key.axis = symbol.split_once('@').unwrap().0.into();
        assert!(key.index());
        key.validate().unwrap();
    }
    key.timeframe = "1m".into();
    key.validate().unwrap();
    key.axis = "NAS".into();
    assert!(key.validate().is_err());
    key.axis = "USI".into();
    key.timeframe = "Y".into();
    assert!(crate::ls_rest::ls_overseas_index_query("Y").is_none());
    key.validate().unwrap();
    assert!(key.consumed_index_year());
}

#[tokio::test]
async fn analysis_kospi200_kis_zero_volume_index_fixture() {
    use axum::{extract::OriginalUri, routing::get, Router};
    let observed = Arc::new(std::sync::Mutex::new(String::new()));
    let capture = observed.clone();
    let app = Router::new().route(
        "/internal/candle-ingestion/history-cache/:symbol",
        get(move |OriginalUri(uri): OriginalUri| {
            let capture = capture.clone();
            async move {
                *capture.lock().unwrap() = uri.to_string();
                let rows = ["090000", "090100", "090200"].map(|time| {
                    serde_json::json!({
                        "stck_bsop_date":"20261002", "stck_cntg_hour":time,
                        "bstp_nmix_oprc":"350.10", "bstp_nmix_hgpr":"352.20",
                        "bstp_nmix_lwpr":"349.00", "bstp_nmix_prpr":"351.20",
                        "cntg_vol":"0"
                    })
                });
                Json(serde_json::json!({"rt_cd":"0","output2":rows}))
            }
        }),
    );
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let base = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let mut p = BrokerProvider {
        http: provider::PAGE_HTTP.clone(),
        gateway: base,
        coordinator: None,
        deadline: None,
    };
    let root = FixtureRoot::new();
    let mut r = request("3m");
    r.key.symbol = "2001".into();
    r.key.adjusted = true;
    r.from = r.to;
    r.as_of = "2026-10-02T00:04:30Z".parse().unwrap();
    r.min_bars = 1;
    let result = read(root.root(), &r, &mut p).await.unwrap();
    server.abort();
    let _ = server.await;
    assert_eq!(result.health, Health::Healthy);
    assert!(result.verified);
    assert_eq!(result.source, "KIS");
    assert_eq!(result.bars[0].state, PeriodState::Closed);
    assert_eq!(result.bars[0].candle.close, 351.20);
    assert_eq!(result.bars[0].candle.volume, 0.0);
    assert!(result.continuity.iter().all(|c| c.state == Health::Healthy));
    let uri = observed.lock().unwrap();
    assert!(uri.starts_with("/internal/candle-ingestion/history-cache/2001?"));
    assert!(uri.contains("axis=J") && uri.contains("period=1m"));
}

#[tokio::test]
async fn analysis_sox_ls_zero_volume_index_fixture() {
    use axum::{routing::post, Router};
    use serde_json::{json, Value};
    let observed = Arc::new(std::sync::Mutex::new(Value::Null));
    let capture = observed.clone();
    let app = Router::new().route("/v2/execute", post(move |Json(v): Json<Value>| {
        let capture = capture.clone();
        async move {
            *capture.lock().unwrap() = v;
            Json(json!({"status":200,"headers":{"tr_cont":"N"},
                "payload":{"rsp_cd":"00000","t3518OutBlock":{"cts_date":""},
                    "t3518OutBlock1":[{"date":"20261002","time":"000000",
                        "open":50.01,"high":50.20,"low":49.90,"price":50.10,"volume":0}]},
                "sent_at":"fixture","attempts":1,"result":"success","outcome_unknown":false,"error":null}))
        }
    }));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let base = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let mut p = BrokerProvider {
        http: provider::PAGE_HTTP.clone(),
        gateway: String::new(),
        coordinator: Some(crate::ls_coordinator::Client::test_fixture(base)),
        deadline: None,
    };
    let root = FixtureRoot::new();
    let mut r = request("D");
    r.key.market = "us".into();
    r.key.axis = "USI".into();
    r.key.symbol = "USI@SOXX".into();
    r.key.session = "regular".into();
    r.from = r.to;
    r.min_bars = 1;
    let result = read(root.root(), &r, &mut p).await.unwrap();
    server.abort();
    let _ = server.await;
    assert_eq!(result.health, Health::Healthy);
    assert!(result.verified);
    assert_eq!(result.source, "LS");
    assert_eq!(result.bars[0].candle.close, 5010.0); // kind=S prices ×100.
    assert_eq!(result.bars[0].candle.volume, 0.0);
    assert_eq!(result.continuity[0].state, Health::Healthy);
    let v = observed.lock().unwrap();
    assert_eq!(v["tr"], "t3518");
    assert_eq!(v["lane"], provider::LS_LANE);
    assert_eq!(v["max_physical_attempts"], 1);
    assert_eq!(v["body"]["t3518InBlock"]["symbol"], "USI@SOXX");
    assert_eq!(v["body"]["t3518InBlock"]["kind"], "S");
    assert_eq!(v["body"]["t3518InBlock"]["jgbn"], "0");
}

struct FixtureRoot {
    root: std::path::PathBuf,
    _owner_test_guard: std::sync::MutexGuard<'static, ()>,
}

// P8-UI-T1: consume the Go publisher's bytes, including NXT's inherited KRX
// date and the ordinary schedule proof. Provider data remain a local fixture.
#[tokio::test]
async fn p8_kis_calendar_restores_daily_and_three_minute_cache() {
    use crate::wts_calendar::{types::CalendarState, Document};
    let root = FixtureRoot::new();
    let raw = include_bytes!("tests/fixtures/p8-wts-calendar.json");
    let path = root.root.join("shared/wts-calendar.json");
    std::fs::write(&path, raw).unwrap();
    for (axis, tf) in [("J", "D"), ("UN", "D"), ("UN", "3m")] {
        let mut r = request(tf);
        r.key.axis = axis.into();
        r.key.session = axis.into();
        r.from = NaiveDate::from_ymd_opt(2026, 10, 12).unwrap();
        r.to = NaiveDate::from_ymd_opt(2026, 10, 13).unwrap();
        r.as_of = if axis == "J" { "2026-10-13T11:10:00Z" } else { "2026-10-13T02:33:00Z" }.parse().unwrap();
        r.min_bars = 1;
        let mut source = r.clone();
        if tf == "3m" {
            source.key.timeframe = "1m".into();
        }
        let mut p = Fixture::new(vec![Ok(full(root.root(), &source))]);
        let result = read(root.root(), &r, &mut p).await.unwrap();
        assert_eq!(
            result.health,
            Health::Healthy,
            "{axis}/{tf}: {:?}",
            result.reason
        );
        assert!(result.verified && !result.bars.is_empty());
        assert_eq!(result.provider_calls, 1);
        assert!(result.bars.iter().any(|b| b.state == PeriodState::Closed));
        println!("P8 {axis}/{tf}: healthy, bars={}", result.bars.len());
    }
    // Calendar state and proof shape do not gate the provider rows.
    let mut r = request("3m");
    r.from = NaiveDate::from_ymd_opt(2026, 10, 12).unwrap();
    r.to = NaiveDate::from_ymd_opt(2026, 10, 13).unwrap();
    r.as_of = "2026-10-13T02:33:00Z".parse().unwrap();
    r.min_bars = 1;
    let mut base=r.clone(); base.key.timeframe="1m".into();
    let supplied=full(root.root(), &base);
    let mut normalized=supplied.clone(); provider::normalize(root.root(), &r, &mut normalized).unwrap();
    let wanted=normalized.bars.into_values().collect::<Vec<_>>();
    for projected in [true, false] {
        let mut doc: Document = serde_json::from_slice(raw).unwrap();
        for row in &mut doc.entries {
            if projected {
                row.entry.state = CalendarState::RuleProjectedOpen;
                row.entry.basis = "rule_projected".into();
            } else {
                row.entry.proof.kind = "legacy-date-only".into();
            }
        }
        std::fs::write(&path, serde_json::to_vec(&doc).unwrap()).unwrap();
        let mut p = Fixture::new(vec![Ok(supplied.clone())]);
        let result = read(root.root(), &r, &mut p).await.unwrap();
        assert_eq!(result.health, Health::Healthy);
        assert_eq!(result.bars.iter().map(|b| b.candle).collect::<Vec<_>>(), wanted);
        assert_eq!(p.requests.len(), 1);
        assert_eq!(load(&root.path(&r.key), &r.key).unwrap().unwrap().bars, wanted);
    }
}
// An explicit actual-input replay: calendar dates come from the untouched
// ledger copy, prices are synthetic. No broker/network/production data access.
#[tokio::test]
#[ignore = "requires P8_UI_T1_F1_REPLAY_ROOT with Go-published actual calendar"]
async fn p8_f1_actual_year_and_special_minutes() {
    let input = std::path::PathBuf::from(std::env::var("P8_UI_T1_F1_REPLAY_ROOT").unwrap());
    assert_eq!(input.parent().unwrap(), std::path::Path::new("/tmp"));
    assert!(input
        .file_name()
        .unwrap()
        .to_str()
        .unwrap()
        .starts_with("P8-UI-T1-F1-"));
    let root = FixtureRoot::new();
    let raw = std::fs::read(input.join("shared/wts-calendar.json")).unwrap();
    std::fs::write(root.root.join("shared/wts-calendar.json"), &raw).unwrap();
    let ledger: serde_json::Value = serde_json::from_slice(
        &std::fs::read(input.join("shared/wts-calendar-history-20261013.json")).unwrap(),
    )
    .unwrap();
    let mut r = request("D");
    r.key.axis = "UN".into();
    r.key.session = "UN".into();
    r.from = NaiveDate::from_ymd_opt(2025, 10, 13).unwrap();
    r.to = NaiveDate::from_ymd_opt(2026, 10, 12).unwrap();
    r.as_of = "2026-10-13T02:33:00Z".parse().unwrap();
    r.min_bars = 240;
    // Independent date labels from source records, not expected() output.
    let bars = ledger["entries"]
        .as_array()
        .unwrap()
        .iter()
        .filter(|e| e["market"] == "kr" && e["venue"] == "krx" && e["state"] == "confirmed_open")
        .filter_map(|e| NaiveDate::parse_from_str(e["date"].as_str().unwrap(), "%Y%m%d").ok())
        .filter(|d| *d >= r.from && *d <= r.to)
        .map(|d| {
            let ts = d.and_hms_opt(0, 0, 0).unwrap().and_utc().timestamp();
            (ts, candle(ts, 100.0))
        })
        .collect();
    let mut p = Fixture::new(vec![Ok(Batch {
        bars,
        ..Batch::default()
    })]);
    let result = read(root.root(), &r, &mut p).await.unwrap();
    assert_eq!(result.health, Health::Healthy, "{:?}", result.reason);
    assert!(result.verified && result.bars.len() >= 240);
    assert_eq!(result.provider_calls, 1);
    println!("P8-F1 actual calendar UN/D 2025-10-13..2026-10-12: {:?}, bars={}, provider calls={} (synthetic OHLCV)",result.health,result.bars.len(),result.provider_calls);
    for date in [(2026, 1, 2), (2026, 10, 12)] {
        let mut minute = request("3m");
        minute.key.axis = "UN".into();
        minute.key.session = "UN".into();
        minute.from = NaiveDate::from_ymd_opt(date.0, date.1, date.2).unwrap();
        minute.to = minute.from;
        // Evaluate each historical session just after its own close (20:15 KST).
        // A January-only fixture cannot certify the latest October minute tail.
        minute.as_of = minute.from.and_hms_opt(11, 15, 0).unwrap().and_utc();
        minute.min_bars = 1;
        // Each sample starts with an empty cache, without the other day's anchors.
        let minute_root = root.root.join(minute.from.to_string());
        std::fs::create_dir_all(minute_root.join("shared")).unwrap();
        std::fs::write(minute_root.join("shared/wts-calendar.json"), &raw).unwrap();
        let minute_root = minute_root.to_str().unwrap();
        let mut source = minute.clone();
        source.key.timeframe = "1m".into();
        let mut p = Fixture::new(vec![Ok(full(minute_root, &source))]);
        let result = read(minute_root, &minute, &mut p).await.unwrap();
        assert_eq!(result.health, Health::Healthy, "{:?}", result.reason);
        assert!(result.verified && !result.bars.is_empty());
        println!(
            "P8-F1 actual calendar UN/3m {}: {:?}, bars={}",
            minute.from,
            result.health,
            result.bars.len()
        );
    }
    let mut doc: crate::wts_calendar::Document = serde_json::from_slice(&raw).unwrap();
    let e = doc
        .entries
        .iter_mut()
        .find(|r| r.entry.proof.kind == "wts-historical-snapshot-v1")
        .unwrap();
    e.entry.date = "20261014".into();
    std::fs::write(
        root.root.join("shared/wts-calendar.json"),
        serde_json::to_vec(&doc).unwrap(),
    )
    .unwrap();
    assert!(crate::wts_calendar::load(root.root()).is_err());
}

impl FixtureRoot {
    fn new() -> Self {
        let guard = lock_owner_tests();
        let root = std::env::temp_dir().join(format!(
            "split-p3a-{}-{}",
            std::process::id(),
            NEXT.fetch_add(1, Ordering::Relaxed)
        ));
        std::fs::create_dir_all(&root).unwrap();
        // The calendar input is identical across these fixtures. Each test
        // still gets its own file and keeps the process-wide owner lock.
        static ENTRIES: std::sync::OnceLock<Vec<crate::wts_calendar::types::MarketCalendarEntry>> =
            std::sync::OnceLock::new();
        let entries = ENTRIES.get_or_init(|| {
            let mut entries = Vec::new();
            let mut day = NaiveDate::from_ymd_opt(2024, 12, 30).unwrap();
            let end = NaiveDate::from_ymd_opt(2026, 12, 31).unwrap();
            while day <= end {
                for (market, venue) in [("kr", "krx"), ("kr", "nxt"), ("us", "regular")] {
                    let e = if day.weekday().num_days_from_monday() < 5 {
                        crate::candle_expectations::tests::ordinary(market, venue, day)
                    } else {
                        crate::candle_expectations::tests::entry(
                            market,
                            venue,
                            day,
                            crate::candle_expectations::CalendarState::ConfirmedClosed,
                        )
                    };
                    entries.push(e);
                }
                day = day.succ_opt().unwrap();
            }
            entries
        });
        crate::wts_calendar::write_fixture(&root, entries.clone());
        Self {
            root,
            _owner_test_guard: guard,
        }
    }
    fn root(&self) -> &str {
        self.root.to_str().unwrap()
    }
    fn path(&self, key: &Key) -> std::path::PathBuf {
        self.root
            .join("history-cache")
            .join(format!("{}.json", key.file_id().unwrap()))
    }
}
impl Drop for FixtureRoot {
    fn drop(&mut self) {
        std::fs::remove_dir_all(&self.root).unwrap();
    }
}
fn request(tf: &str) -> Request {
    Request {
        key: Key {
            market: "kr".into(),
            axis: "J".into(),
            symbol: "005930".into(),
            timeframe: tf.into(),
            adjusted: !tf.ends_with('m'),
            session: "J".into(),
        },
        from: NaiveDate::from_ymd_opt(2026, 9, 28).unwrap(),
        to: NaiveDate::from_ymd_opt(2026, 10, 2).unwrap(),
        as_of: if tf.ends_with('m') { "2026-10-03T00:00:00Z" } else { "2026-10-05T11:10:00Z" }.parse().unwrap(),
        min_bars: 3,
    }
}
fn candle(ts: i64, price: f64) -> Candle {
    Candle::new(ts, price, price + 1.0, price - 1.0, price, 10.0)
}
fn full(root: &str, r: &Request) -> Batch {
    let bars: BTreeMap<_, _> = expected(root, r)
        .unwrap()
        .iter()
        .map(|e| (e.ts, candle(e.ts, 100.0)))
        .collect();
    Batch {
        received_at: Some(r.as_of),
        row_received: bars.keys().map(|ts| (*ts, r.as_of)).collect(),
        bars,
        ..Batch::default()
    }
}
struct Fixture {
    responses: VecDeque<std::result::Result<Batch, Failure>>,
    requests: Vec<Request>,
}
impl Fixture {
    fn new(batches: Vec<std::result::Result<Batch, Failure>>) -> Self {
        Self {
            responses: batches.into(),
            requests: vec![],
        }
    }
}
impl Provider for Fixture {
    async fn fetch(
        &mut self,
        r: &Request,
        calls: &mut usize,
    ) -> std::result::Result<Batch, Failure> {
        self.requests.push(r.clone());
        *calls += 1;
        self.responses
            .pop_front()
            .expect("unexpected provider call")
    }
}

#[tokio::test]
async fn s1_all_sessions_watch_health_uses_closed_depth_and_provider_state() {
    let root = FixtureRoot::new();
    let min_bars = 3;
    let first = "2026-10-02T13:30:00Z".parse::<DateTime<Utc>>().unwrap().timestamp();
    let as_of = "2026-10-02T13:33:30Z".parse::<DateTime<Utc>>().unwrap();
    for (case, closed, pending, failure, health, reason) in [
        ("GAP", min_bars - 1, false, false, Health::Gap, Some("insufficient_closed_history")),
        ("READY", min_bars, false, false, Health::Healthy, None),
        ("PENDING", min_bars, true, false, Health::Unverified, Some("history_backfill_in_progress")),
        ("FAILED", min_bars, true, true, Health::QueryFailed, Some("provider_query_failed")),
    ] {
        for watch_bot in [false, true] {
            let mut r = request("1m");
            r.key.market = "us".into();
            r.key.axis = "NAS".into();
            r.key.session = "all".into();
            r.key.symbol = format!("{case}{}", if watch_bot { "WATCH" } else { "SCREEN" });
            r.from = r.to;
            r.as_of = as_of;
            r.min_bars = min_bars;
            // Keep one forming row so total rows alone cannot authorize entry.
            let bars = ((min_bars - closed)..=min_bars).map(|i| {
                let ts = first + i as i64 * 60;
                (ts, candle(ts, 100.0 + i as f64))
            }).collect::<BTreeMap<_, _>>();
            let row_at = as_of - chrono::Duration::seconds(5);
            let batch = Batch {
                row_received: bars.keys().map(|ts| (*ts, row_at)).collect(),
                bars,
                received_at: Some(as_of),
                pending_before: pending.then_some(r.to),
                failure: failure.then(Failure::query),
                ..Default::default()
            };
            let expected_bars = batch.bars.values().copied().collect::<Vec<_>>();
            let mut p = Fixture::new(vec![Ok(batch.clone()), Ok(batch)]);
            assert!(!root.path(&r.key).exists());
            for _ in 0..2 {
                let result = read_for_consumer(root.root(), &r, &mut p, watch_bot).await.unwrap();
                assert_eq!(result.bars.iter().map(|b| b.candle).collect::<Vec<_>>(), expected_bars);
                assert_eq!(result.bars.iter().filter(|b| b.state == PeriodState::Closed).count(), closed);
                assert_eq!(result.bars.last().unwrap().state, PeriodState::Forming);
                assert_eq!(result.verified, !pending && !failure);
                assert!(result.protection_requires_fresh_realtime_quote);
                if watch_bot {
                    assert_eq!(result.health, health);
                    assert_eq!(result.reason.as_deref(), reason);
                    assert_eq!(result.block_new_buy, health != Health::Healthy);
                    assert_eq!(result.block_additional_entry, result.block_new_buy);
                    assert_eq!(result.last_required_closed_ts, Some(first + (min_bars as i64 - 1) * 60));
                    let receipt = result.latest_received.unwrap();
                    assert_eq!((receipt.ts, receipt.at), (first + min_bars as i64 * 60, row_at));
                    assert!(result.bars.iter().all(|b| b.provider_received && b.bar_observed_at == Some(row_at)));
                } else {
                    assert_eq!(result.health, if health == Health::Gap { Health::Healthy } else { health });
                    assert!(result.block_new_buy && result.block_additional_entry);
                    assert!(result.last_required_closed_ts.is_none());
                }
                assert!(segments::load_native(root.root(), &r.key, false).unwrap().is_some());
                assert!(!root.root.join("history-cache/segments-v2").exists());
            }
            assert_eq!(p.requests.len(), 2);
        }
    }
}

#[tokio::test]
async fn s1_common_http_all_sessions_without_desk_keeps_desk_validation() {
    use axum::{routing::post, Router};
    use serde_json::json;

    let root = FixtureRoot::new();
    let app = Router::new().route("/v2/execute", post(|| async {
        Json(json!({"status":200,"attempts":1,"result":"success","outcome_unknown":false,"error":null,
            "headers":{"tr_cont":"N"},"payload":{"rsp_cd":"00000","g3203OutBlock":{"cts_date":""},
            "g3203OutBlock1":[{"date":"20261002","loctime":"093100","open":100,"high":101,
                "low":99,"close":100,"exevol":10}]}}))
    }));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let gateway = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let state = Arc::new(crate::state::EngineState {
        data_root: root.root().into(), gateway_internal_url: gateway.clone(), ..Default::default()
    });
    let mut input: control::HttpRequest = serde_json::from_value(json!({
        "key":{"market":"us","axis":"NAS","symbol":"S1HTTP","timeframe":"1m","adjusted":false,"session":"all"},
        "from":"2026-10-02","to":"2026-10-02","as_of":"2026-10-02T13:35:00Z","min_bars":3
    })).unwrap();
    let Json(result) = provider::TEST_COORDINATOR.scope(
        crate::ls_coordinator::Client::test_fixture(gateway),
        Box::pin(api(State(state.clone()), Json(input.clone()))),
    ).await.unwrap();
    assert_eq!(result.provider_calls, 1);
    assert_eq!(result.health, Health::Healthy);
    assert_eq!(result.bars.len(), 1);
    assert_eq!(result.bars[0].candle.close, 100.0);
    assert_eq!(result.key.session, "all");
    assert!(result.desk_chart_response.is_none());
    assert!(!root.root.join("history-cache/segments-v2").exists());

    input.key.session = "regular".into();
    input.desk = Some(crate::ls_overseas_chart::desk::DeskHistoryRequest {
        days: Some(1), to: Some("20261002".into()), limit: 100, include_today: true, validation: None
    });
    let (code, Json(body)) = api(State(state.clone()), Json(input.clone())).await.unwrap_err();
    assert_eq!(code, StatusCode::BAD_REQUEST);
    assert_eq!(body["error"], "desk request requires all sessions");

    input.key.session = "all".into();
    input.desk.as_mut().unwrap().to = Some("invalid-date".into());
    let (code, Json(body)) = api(State(state), Json(input)).await.unwrap_err();
    assert_eq!(code, StatusCode::BAD_REQUEST);
    assert_eq!(body["error"], "invalid desk range");
    server.abort();
    let _ = server.await;
}

#[tokio::test]
async fn overlap_discard_refetch_and_rights_detection() {
    let root = FixtureRoot::new();
    let r = request("D");
    let mut first = Fixture::new(vec![Ok(full(root.root(), &r))]);
    assert_eq!(
        read(root.root(), &r, &mut first).await.unwrap().health,
        Health::Healthy
    );
    let mut changed = full(root.root(), &r);
    let last = *changed.bars.last_key_value().unwrap().0;
    changed.bars.insert(last, candle(last, 200.0));
    let mut replacement = full(root.root(), &r);
    let oldest = *replacement.bars.first_key_value().unwrap().0;
    replacement.bars.remove(&oldest);
    replacement.bars.insert(last, candle(last, 200.0));
    let mut p = Fixture::new(vec![Ok(changed), Ok(replacement)]);
    let response = read(root.root(), &r, &mut p).await.unwrap();
    assert!(response.discarded && !response.block_new_buy && !response.block_additional_entry);
    assert_eq!(response.health, Health::Healthy);
    assert_eq!(response.bars.len(), 5);
    assert_eq!(response.bars.last().unwrap().candle.close, 200.0);
    assert_eq!(p.requests.len(), 2);
    assert_eq!(p.requests[1].from, r.from);
    let saved = load(&root.path(&r.key), &r.key).unwrap().unwrap();
    assert_eq!(saved.bars.len(), 5); // oldest row was also received in the fresh first walk
    assert_eq!(saved.bars[0], full(root.root(), &r).bars[&oldest]);
    // The completed sparse range can use a warm tail. A rights change still
    // replaces the snapshot using a full provider read.
    let mut rights = full(root.root(), &r);
    rights.rights_changed = true;
    let mut p = Fixture::new(vec![Ok(rights.clone()), Ok(rights)]);
    let response = read(root.root(), &r, &mut p).await.unwrap();
    assert!(response.discarded && response.verified);
    assert_eq!(p.requests.len(), 2);
    assert_eq!(p.requests[1].from, r.from);
    assert_eq!(response.bars.len(), 5);
    assert!(response.bars.iter().all(|bar| bar.candle.close == 100.0));
    // Once coverage is complete the next query is tail-only. Rights still
    // require a full refetch; its failure preserves the newly received rows.
    let anchors = full(root.root(), &r);
    let mut rights = anchors;
    rights.rights_changed = true;
    let mut p = Fixture::new(vec![
        Ok(rights),
        Err(Failure {
            health: Health::QueryFailed,
            reason: "fixture_failure",
        }),
    ]);
    let response = read(root.root(), &r, &mut p).await.unwrap();
    assert!(response.discarded && !response.verified);
    assert_eq!(response.bars.len(), 5);
    assert!(response.bars.iter().all(|b| b.candle.close == 100.0));
    assert_eq!(load(&root.path(&r.key), &r.key).unwrap().unwrap().bars, response.bars.iter().map(|b| b.candle).collect::<Vec<_>>());
}

#[tokio::test]
async fn forming_is_saved_and_replaced_once_after_session_close() {
    let root = FixtureRoot::new();
    let mut r = request("D"); r.from=r.to; r.min_bars=1;
    r.as_of="2026-10-02T20:59:59Z".parse().unwrap();
    let ts=r.to.and_hms_opt(0,0,0).unwrap().and_utc().timestamp();
    let mut p=Fixture::new(vec![Ok(Batch {bars:[(ts,candle(ts,100.0))].into(), received_at: Some(r.as_of), row_received: [(ts, r.as_of)].into(), ..Default::default()})]);
    let forming=read(root.root(),&r,&mut p).await.unwrap();
    assert_eq!(forming.bars[0].state,PeriodState::Forming);
    assert!(forming.bars[0].current_bar);
    assert_eq!(load(&root.path(&r.key),&r.key).unwrap().unwrap().bars,vec![candle(ts,100.0)]);
    r.as_of="2026-10-02T21:00:00Z".parse().unwrap();
    let mut unclocked = Fixture::new(vec![Ok(Batch {
        bars: [(ts, candle(ts, 100.0))].into(),
        received_at: Some(r.as_of),
        ..Default::default()
    })]);
    let unknown = read(root.root(), &r, &mut unclocked).await.unwrap();
    assert_eq!(unknown.bars[0].bar_observed_at, None);
    assert_eq!(unknown.bars[0].state, PeriodState::Forming);
    let mut p=Fixture::new(vec![Ok(Batch {bars:[(ts,candle(ts,200.0))].into(), received_at: Some(r.as_of), row_received: [(ts, r.as_of)].into(), ..Default::default()})]);
    let closed=read(root.root(),&r,&mut p).await.unwrap();
    assert_eq!(closed.bars.len(),1);
    assert_eq!(closed.bars[0].state,PeriodState::Closed);
    assert!(!closed.bars[0].current_bar);
    assert_eq!(closed.bars[0].candle,candle(ts,200.0));
    assert_eq!(load(&root.path(&r.key),&r.key).unwrap().unwrap().bars,vec![candle(ts,200.0)]);
}

#[tokio::test]
async fn continuity_distinguishes_gaps_no_trade_not_provided_and_query_failure_then_recovers() {
    let root = FixtureRoot::new();
    let r = request("D");
    let ts = expected(root.root(), &r).unwrap()[1].ts;
    let mut gap = full(root.root(), &r);
    let last = *gap.bars.last_key_value().unwrap().0;
    gap.bars.remove(&last);
    let mut no_trade = full(root.root(), &r);
    no_trade.absences.insert(ts, Health::NoTrade);
    no_trade.bars.remove(&ts);
    let cases = vec![
        (Ok(gap), Health::Healthy),
        (Ok(no_trade), Health::Healthy),
        (Ok(Batch { received_at: Some(r.as_of), ..Batch::default() }), Health::Gap),
        (
            Err(Failure {
                health: Health::QueryFailed,
                reason: "fixture_failure",
            }),
            Health::QueryFailed,
        ),
    ];
    for (batch, health) in cases {
        discard(&root.path(&r.key)).unwrap();
        let mut p = Fixture::new(vec![batch]);
        let response = read(root.root(), &r, &mut p).await.unwrap();
        assert_eq!(response.health, health);
        if health == Health::Healthy {
            assert_eq!(response.bars.len(), 4);
            assert_eq!(response.last_required_closed_ts, response.bars.last().map(|b| b.candle.ts));
        } else { assert!(response.bars.is_empty()); }
        assert_eq!(response.block_new_buy, health != Health::Healthy);
        assert_eq!(response.block_additional_entry, health != Health::Healthy);
        assert!(response.protection_requires_fresh_realtime_quote);
    }
    let mut p = Fixture::new(vec![Ok(full(root.root(), &r))]);
    let response = read(root.root(), &r, &mut p).await.unwrap();
    assert_eq!(response.health, Health::Healthy);
    assert!(!response.block_new_buy && !response.block_additional_entry);
    assert_eq!(
        response.last_required_closed_ts,
        response.bars.last().map(|b| b.candle.ts)
    );
    // A successful but incomplete overlap cannot bless saved rows.
    let mut empty = Fixture::new(vec![Ok(Batch::default())]);
    let response = read(root.root(), &r, &mut empty).await.unwrap();
    assert_eq!(response.health, Health::Unverified);
    assert_eq!(response.bars.iter().map(|b| b.candle).collect::<Vec<_>>(), full(root.root(), &r).bars.into_values().collect::<Vec<_>>());
    assert!(!response.verified);
    // Missing calendar data still queries the broker; its actual failure is reported.
    let mut unsupported = r.clone();
    unsupported.from = NaiveDate::from_ymd_opt(2027, 1, 1).unwrap();
    unsupported.to = unsupported.from;
    let mut p = Fixture::new(vec![Err(Failure { health: Health::QueryFailed, reason: "fixture_failure" })]);
    assert_eq!(
        read(root.root(), &unsupported, &mut p)
            .await
            .unwrap()
            .health,
        Health::QueryFailed
    );
    assert_eq!(p.requests.len(), 1);
}

#[tokio::test]
async fn identity_axes_sessions_adjustment_and_benchmarks_are_separate() {
    let root = FixtureRoot::new();
    let r = request("D");
    let mut keys = vec![r.key.clone()];
    for axis in ["NX", "UN"] {
        let mut k = r.key.clone();
        k.axis = axis.into();
        k.session = axis.into();
        keys.push(k);
    }
    let mut k = r.key.clone();
    k.adjusted = false;
    keys.push(k);
    for symbol in ["0001", "1001"] {
        let mut k = r.key.clone();
        k.symbol = symbol.into();
        keys.push(k);
    }
    let mut k = r.key.clone();
    k.market = "us".into();
    k.axis = "SPI".into();
    k.symbol = "SPI@SPX".into();
    k.session = "regular".into();
    keys.push(k);
    let ids = keys
        .iter()
        .map(|k| {
            k.validate().unwrap();
            k.file_id().unwrap()
        })
        .collect::<std::collections::BTreeSet<_>>();
    assert_eq!(ids.len(), keys.len());
    for key in keys {
        let mut query = r.clone();
        query.key = key;
        if !finality::applies(&query.key) { query.as_of = "2026-10-03T00:00:00Z".parse().unwrap(); }
        let mut p = Fixture::new(vec![Ok(full(root.root(), &query))]);
        assert_eq!(
            read(root.root(), &query, &mut p).await.unwrap().health,
            Health::Healthy
        );
    }
    let mut invalid = r.key.clone();
    invalid.symbol = "0001".into();
    invalid.axis = "NX".into();
    invalid.session = "NX".into();
    assert!(invalid.validate().is_err());
}

#[tokio::test]
async fn loopback_ls_and_kis_raw_sources_lane_and_one_attempt() {
    use axum::{
        routing::{get, post},
        Router,
    };
    use serde_json::{json, Value};
    let observed = Arc::new(std::sync::Mutex::new(Vec::<Value>::new()));
    let capture = observed.clone();
    let app=Router::new().route("/v2/execute",post(move |Json(v):Json<Value>| {
        let capture=capture.clone();async move {
            capture.lock().unwrap().push(v.clone());
            let tr=v["tr"].as_str().unwrap();
            let daytime=v["body"]["g3203InBlock"]["sdate"]=="20260927";
            let tail=v["body"]["g3203InBlock"]["cts_date"].as_str().unwrap_or("");
            let payload=if daytime {
                if tail.is_empty() { json!({"rsp_cd":"00000","g3203OutBlock":{"cts_date":"20260927","cts_time":"220000"},"g3203OutBlock1":[{"date":"20260928","loctime":"030100","open":100,"high":101,"low":99,"close":100,"exevol":10}]}) }
                else { json!({"rsp_cd":"00000","g3203OutBlock":{"cts_date":""},"g3203OutBlock1":[{"date":"20260927","loctime":"200100","open":100,"high":101,"low":99,"close":100,"exevol":10}]}) }
            } else {match tr {
                "g3203" if v["body"]["g3203InBlock"]["ncnt"] == 240 =>
                    json!({"rsp_cd":"00000","g3203OutBlock":{"cts_date":""},"g3203OutBlock1":[{"date":"20261002","loctime":"160000","open":200,"high":205,"low":196,"close":203,"exevol":1234}]}),
                "g3203"=>json!({"rsp_cd":"00000","g3203OutBlock":{"cts_date":""},"g3203OutBlock1":[{"date":"20261002","loctime":"093100","open":100,"high":101,"low":99,"close":100,"exevol":10}]}),
                "t3518"=>json!({"rsp_cd":"00000","t3518OutBlock":{"cts_date":""},"t3518OutBlock1":[{"date":"20261002","time":"000000","open":1,"high":1.01,"low":0.99,"price":1,"volume":10}]}),
                _=>json!({"rsp_cd":"00000","g3204OutBlock":{"cts_date":""},"g3204OutBlock1":[{"date":"20261002","open":100,"high":101,"low":99,"close":100,"volume":10}]})
            }};
            Json(json!({"status":200,"headers":{"tr_cont":if daytime && tail.is_empty() { "Y" } else { "N" }},"payload":payload,"sent_at":"fixture","attempts":1,"result":"success","outcome_unknown":false,"error":null}))
        }
    })).route("/internal/candle-ingestion/history-cache/:symbol",get(||async {Json(json!({"rt_cd":"0","output2":[{"stck_bsop_date":"20261002","stck_oprc":"100","stck_hgpr":"101","stck_lwpr":"99","stck_clpr":"100","acml_vol":"10","flng_cls_code":"01"}]}))}));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let base = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let mut p = BrokerProvider {
        http: provider::PAGE_HTTP.clone(),
        gateway: base.clone(),
        coordinator: Some(crate::ls_coordinator::Client::test_fixture(base)),
        deadline: None,
    };
    let mut r = request("D");
    r.from = r.to;
    let mut calls = 0;
    assert!(p.fetch(&r, &mut calls).await.unwrap().rights_changed);
    r.key.market = "us".into();
    r.key.axis = "NAS".into();
    r.key.symbol = "AAPL".into();
    r.key.session = "regular".into();
    assert_eq!(p.fetch(&r, &mut calls).await.unwrap().bars.len(), 1);
    r.key.timeframe = "1m".into();
    r.key.adjusted = false;
    let minute = p.fetch(&r, &mut calls).await.unwrap();
    assert_eq!(
        *minute.bars.first_key_value().unwrap().0,
        "2026-10-02T13:30:00Z"
            .parse::<DateTime<Utc>>()
            .unwrap()
            .timestamp()
    );
    r.key.timeframe = "240m".into();
    let native_start = "2026-10-02T16:00:00Z".parse::<DateTime<Utc>>().unwrap().timestamp();
    let native = Candle::new(native_start, 200., 205., 196., 203., 1234.);
    assert_eq!(
        p.fetch(&r, &mut calls).await.unwrap().bars,
        [(native_start, native)].into()
    );
    r.key.timeframe = "1m".into();
    r.key.session = "daytime".into();
    r.from = NaiveDate::from_ymd_opt(2026, 9, 28).unwrap();
    r.to = r.from;
    let daytime = p.fetch(&r, &mut calls).await.unwrap();
    assert_eq!(daytime.bars.len(), 2);
    assert_eq!(
        *daytime.bars.first_key_value().unwrap().0,
        "2026-09-28T00:00:00Z"
            .parse::<DateTime<Utc>>()
            .unwrap()
            .timestamp()
    );
    r.key.session = "regular".into();
    r.key.timeframe = "D".into();
    r.key.adjusted = true;
    r.key.symbol = "SPI@SPX".into();
    r.key.axis = "SPI".into();
    assert_eq!(
        p.fetch(&r, &mut calls)
            .await
            .unwrap()
            .bars
            .values()
            .next()
            .unwrap()
            .close,
        100.0
    );
    let ls_sends = {
        let observed = observed.lock().unwrap();
        let widths: Vec<_> = observed.iter().filter(|v| v["tr"] == "g3203")
            .map(|v| v["body"]["g3203InBlock"]["ncnt"].as_u64().unwrap()).collect();
        assert_eq!(widths, [1, 240, 1, 1]);
        for v in observed.iter() {
            assert_eq!(v["lane"], provider::LS_LANE);
            assert_eq!(v["max_physical_attempts"], 1);
            assert_eq!(v["profile"], "prod");
        }
        observed.len()
    };
    // Hard bound applies across overlap and refetch, not per page/walk.
    let mut exhausted = provider::MAX_CALLS;
    assert_eq!(
        p.fetch(&r, &mut exhausted).await.unwrap().failure.unwrap().health,
        Health::QueryFailed
    );
    assert_eq!(observed.lock().unwrap().len(), ls_sends);
    server.abort();
    let _ = server.await;
}

#[test]
fn kr_minute_aggregation_uses_received_source_rows() {
    let root = FixtureRoot::new();
    let mut r = request("3m");
    r.from = r.to;
    r.as_of = "2026-10-02T00:04:30Z".parse().unwrap();
    r.min_bars = 1;
    let mut base = r.clone();
    base.key.timeframe = "1m".into();
    let mut raw = full(root.root(), &base);
    let first = *raw.bars.first_key_value().unwrap().0;
    provider::normalize(root.root(), &r, &mut raw).unwrap();
    assert_eq!(raw.bars[&first].volume, 30.0);
    let mut incomplete = full(root.root(), &base);
    incomplete.bars.remove(&first);
    provider::normalize(root.root(), &r, &mut incomplete).unwrap();
    assert_eq!(incomplete.bars[&first].volume, 20.0);
    assert!(incomplete.absences.is_empty());
    let mut invalid = base.key.clone();
    invalid.adjusted = true;
    assert!(invalid.validate().is_err());
}

// SPLIT-P3A-F1: Astra counterexamples retained as regression tests.
#[tokio::test]
async fn review_kis_daily_accepts_official_close_field() {
    use axum::{routing::get, Router};
    let app = Router::new().route(
        "/internal/candle-ingestion/history-cache/:symbol",
        get(|| async {
            Json(serde_json::json!({"rt_cd":"0","output2":[{
                "stck_bsop_date":"20261002","stck_oprc":"100","stck_hgpr":"101",
                "stck_lwpr":"99","stck_clpr":"100","acml_vol":"10","flng_cls_code":"00"
            }]}))
        }),
    );
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let base = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let mut p = BrokerProvider {
        http: provider::PAGE_HTTP.clone(),
        gateway: base,
        coordinator: None,
        deadline: None,
    };
    let mut r = request("D");
    r.from = r.to;
    let result = p.fetch(&r, &mut 0).await;
    server.abort();
    let _ = server.await;
    println!(
        "official daily row outcome: {:?}",
        result.as_ref().map(|b| b.bars.len())
    );
    assert!(result.is_ok(), "valid KIS output2 stck_clpr must parse");
}
#[tokio::test]
async fn review_forward_range_requeries_saved_anchors() {
    struct RangeProvider {
        root: String,
        requests: Vec<Request>,
    }
    impl Provider for RangeProvider {
        async fn fetch(
            &mut self,
            r: &Request,
            calls: &mut usize,
        ) -> std::result::Result<Batch, Failure> {
            self.requests.push(r.clone());
            *calls += 1;
            Ok(full(&self.root, r))
        }
    }
    let root = FixtureRoot::new();
    let mut p = RangeProvider {
        root: root.root().into(),
        requests: vec![],
    };
    let mut r = request("D");
    assert_eq!(
        read(root.root(), &r, &mut p).await.unwrap().health,
        Health::Healthy
    );
    r.from = NaiveDate::from_ymd_opt(2026, 10, 5).unwrap();
    r.to = NaiveDate::from_ymd_opt(2026, 10, 9).unwrap();
    r.as_of = "2026-10-10T00:00:00Z".parse().unwrap();
    let result = read(root.root(), &r, &mut p).await.unwrap();
    println!(
        "forward result: {:?}, reason={:?}, fetch={}..{}",
        result.health, result.reason, p.requests[1].from, p.requests[1].to
    );
    assert_eq!(
        result.health,
        Health::Healthy,
        "available healthy new range must include saved anchors in requery"
    );
}
#[test]
fn review_mixed_trade_minutes_are_not_no_trade() {
    let root = FixtureRoot::new();
    let mut r = request("3m");
    r.from = r.to;
    r.min_bars = 1;
    r.as_of = "2026-10-02T00:04:30Z".parse().unwrap();
    let mut base = r.clone();
    base.key.timeframe = "1m".into();
    let mut raw = full(root.root(), &base);
    let first = *raw.bars.first_key_value().unwrap().0;
    raw.bars.get_mut(&first).unwrap().volume = 0.0;
    raw.absences.insert(first, Health::NoTrade);
    provider::normalize(root.root(), &r, &mut raw).unwrap();
    println!(
        "mixed 3m result: candle={:?}, absence={:?}",
        raw.bars.get(&first),
        raw.absences.get(&first)
    );
    assert!(
        raw.bars.contains_key(&first),
        "two traded minutes plus one explicit zero-volume row is not an entirely no-trade 3m bar"
    );
    assert_eq!(raw.bars[&first].volume, 20.0);
}

#[tokio::test]
async fn review_required_end_follows_as_of_not_truncated_to() {
    let root = FixtureRoot::new();
    let mut r = request("D");
    let required_end = expected(root.root(), &r).unwrap().last().unwrap().ts;
    r.to = NaiveDate::from_ymd_opt(2026, 10, 1).unwrap();
    let mut p = Fixture::new(vec![Ok(full(root.root(), &r))]);
    let result = read(root.root(), &r, &mut p).await.unwrap();
    println!(
        "stale end: health={:?}, block_new_buy={}, declared_last={:?}, as_of_required={}",
        result.health, result.block_new_buy, result.last_required_closed_ts, required_end
    );
    assert!(!result.block_new_buy);
    assert_eq!(result.bars.len(), 4);
    assert_eq!(result.last_required_closed_ts, result.bars.last().map(|b| b.candle.ts));
}

// SPLIT-P3A-F2: retain the r2 monthly counterexample without weakened assertions.

#[tokio::test]
async fn review_r2_month_is_closed_after_post_boundary_receipt_without_calendar_lock() {
    let root = FixtureRoot::new();
    let mut r = request("M");
    r.from = NaiveDate::from_ymd_opt(2026, 10, 1).unwrap();
    r.to = NaiveDate::from_ymd_opt(2026, 10, 31).unwrap();
    r.as_of = "2026-11-01T00:00:00Z".parse().unwrap();
    r.min_bars = 1;
    let ex = expected(root.root(), &r).unwrap();
    assert_eq!(ex.len(), 1);
    assert_eq!(ex[0].state, PeriodState::Closed, "period end needs no next-trading-day receipt");
    r.as_of = "2026-11-02T11:10:00Z".parse().unwrap();
    let ex = expected(root.root(), &r).unwrap();
    assert_eq!(ex[0].state, PeriodState::Closed);
    let mut current = r.clone();
    current.from = NaiveDate::from_ymd_opt(2026, 11, 1).unwrap();
    current.to = current.from;
    println!(
        "current period: {:?}",
        expected(root.root(), &current).err()
    );
    let mut p = Fixture::new(vec![Ok(full(root.root(), &r))]);
    let result = read(root.root(), &r, &mut p).await.unwrap();
    println!(
        "month-start holiday: health={:?}, reason={:?}, calls={}, required={:?}, expected={}",
        result.health,
        result.reason,
        result.provider_calls,
        result.last_required_closed_ts,
        ex[0].ts
    );
    assert_eq!(
        result.health,
        Health::Healthy,
        "next trading day response must confirm October without requiring a closed November bar"
    );
    assert_eq!(result.last_required_closed_ts, Some(ex[0].ts));
    assert!(!result.block_new_buy && !result.block_additional_entry);
    assert_eq!(result.provider_calls, 1);
}

#[tokio::test]
async fn review_r2_week_and_day_keep_provider_rows_with_unknown_calendar() {
    use crate::candle_expectations::CalendarState;
    let root = FixtureRoot::new();
    let holiday = NaiveDate::from_ymd_opt(2026, 11, 2).unwrap();
    let mut entries = Vec::new();
    let mut day = NaiveDate::from_ymd_opt(2026, 10, 26).unwrap();
    let end = NaiveDate::from_ymd_opt(2026, 11, 8).unwrap();
    while day <= end {
        entries.push(
            if day == holiday || day.weekday().num_days_from_monday() >= 5 {
                crate::candle_expectations::tests::entry(
                    "kr",
                    "krx",
                    day,
                    CalendarState::ConfirmedClosed,
                )
            } else {
                crate::candle_expectations::tests::ordinary("kr", "krx", day)
            },
        );
        day = day.succ_opt().unwrap();
    }
    crate::wts_calendar::write_fixture(&root.root, entries.clone());
    // Monday's confirmed holiday has not started the new week. D must also
    // walk past the holiday and weekend to Friday's settled provider bar.
    for tf in ["W", "D"] {
        let mut r = request(tf);
        r.from = NaiveDate::from_ymd_opt(2026, 10, 26).unwrap();
        r.to = NaiveDate::from_ymd_opt(2026, 10, 31).unwrap();
        r.as_of = "2026-11-02T00:00:00Z".parse().unwrap();
        r.min_bars = 1;
        let ex = expected(root.root(), &r).unwrap();
        let last = ex.last().unwrap();
        assert_eq!(last.state, PeriodState::Closed, "no next-trading-day gate");
        assert_eq!(last.date, NaiveDate::from_ymd_opt(2026, 10, 30).unwrap());
        r.as_of = "2026-11-03T11:10:00Z".parse().unwrap();
        let ex = expected(root.root(), &r).unwrap();
        let last = ex.last().unwrap();
        assert_eq!(last.state, PeriodState::Closed);
        let mut p = Fixture::new(vec![Ok(full(root.root(), &r))]);
        let result = read(root.root(), &r, &mut p).await.unwrap();
        println!(
            "{tf} after holiday: health={:?}, calls={}, required={:?}",
            result.health, result.provider_calls, result.last_required_closed_ts
        );
        assert_eq!(result.health, Health::Healthy, "{tf}");
        assert_eq!(result.last_required_closed_ts, Some(last.ts), "{tf}");
        assert!(
            !result.block_new_buy && !result.block_additional_entry,
            "{tf}"
        );
        assert_eq!(result.provider_calls, 1, "{tf}");
    }
    // Unknown authority must not block the requested provider period.
    let unknown = entries.iter_mut().find(|e| e.date == "20261102").unwrap();
    *unknown =
        crate::candle_expectations::tests::entry("kr", "krx", holiday, CalendarState::Unverified);
    crate::wts_calendar::write_fixture(&root.root, entries);
    let mut r = request("W");
    r.from = NaiveDate::from_ymd_opt(2026, 10, 26).unwrap();
    r.to = NaiveDate::from_ymd_opt(2026, 10, 31).unwrap();
    r.as_of = "2026-11-02T00:00:00Z".parse().unwrap();
    r.min_bars = 1;
    let supplied = full(root.root(), &r);
    let ts=*supplied.bars.last_key_value().unwrap().0;
    let mut p = Fixture::new(vec![Ok(supplied)]);
    let result = read(root.root(), &r, &mut p).await.unwrap();
    println!(
        "unknown week boundary: health={:?}, calls={}, required={:?}",
        result.health, result.provider_calls, result.last_required_closed_ts
    );
    assert_eq!(result.health, Health::Healthy);
    assert_eq!(result.bars.len(), 1);
    assert_eq!(result.bars[0].candle, candle(ts, 100.0));
    assert_eq!(result.last_required_closed_ts, Some(ts));
    assert_eq!(result.provider_calls, 1);
    assert_eq!(p.requests.len(), 1);
}

// Keep the calendar grid checks while comparing KR 1m assembly and US native rows.
#[test]
fn split_p3b_large_minutes_share_complete_source_grid() {
    let root = FixtureRoot::new();
    for (market, axis, symbol, session) in
        [("kr", "J", "005930", "J"), ("us", "NAS", "AAPL", "regular")]
    {
        for tf in ["10m", "60m", "120m", "240m"] {
            let mut r = request(tf);
            r.from = r.to;
            r.key.market = market.into();
            r.key.axis = axis.into();
            r.key.symbol = symbol.into();
            r.key.session = session.into();
            r.validate().unwrap();
            let mut source = r.clone();
            source.key.timeframe = "1m".into();
            let minutes = expected(root.root(), &source).unwrap();
            let step = i64::from(crate::candle_time::minute_ncnt(tf).unwrap()) * 60;
            let mut groups = BTreeMap::<i64, (usize, i64)>::new();
            for m in &minutes {
                let group = groups.entry(m.ts.div_euclid(step) * step).or_default();
                group.0 += 1;
                group.1 = group.1.max(m.settled_at);
            }
            let grid = expected(root.root(), &r).unwrap();
            assert_eq!(grid.len(), groups.len(), "{market} {tf}");
            for bucket in &grid {
                assert_eq!(bucket.settled_at, groups[&bucket.ts].1, "{market} {tf}");
            }
            if market == "kr" {
                let mut raw = full(root.root(), &source);
                provider::normalize(root.root(), &r, &mut raw).unwrap();
                for bucket in &grid {
                    assert_eq!(
                        raw.bars[&bucket.ts].volume,
                        groups[&bucket.ts].0 as f64 * 10.0,
                        "{market} {tf}"
                    );
                }
            } else {
                let date = r.to.format("%Y%m%d").to_string();
                let ts = crate::us_session::local_yyyymmdd_hhmmss_to_epoch(&date, "120000");
                let outside = crate::us_session::local_yyyymmdd_hhmmss_to_epoch(&date, "160000");
                let native = Candle::new(ts, 100., 109., 97., 104., 37.);
                let mut raw = Batch {
                    bars: [(ts, native), (outside, candle(outside, 9999.))].into(),
                    ..Default::default()
                };
                provider::normalize(root.root(), &r, &mut raw).unwrap();
                assert_eq!(raw.bars, [(ts, native)].into(), "{market} {tf}");
                if tf == "240m" {
                    let zero = Candle { volume: 0., ..native };
                    raw.bars.insert(ts, zero);
                    provider::normalize(root.root(), &r, &mut raw).unwrap();
                    assert_eq!(raw.bars, [(ts, zero)].into());
                    raw.bars.remove(&ts);
                    for absence in [None, Some(Health::NoTrade)] {
                        raw.absences = absence.into_iter().map(|state| (ts, state)).collect();
                        provider::normalize(root.root(), &r, &mut raw).unwrap();
                        assert!(raw.bars.is_empty());
                        assert_eq!(raw.absences.get(&ts).copied(), absence);
                    }
                }
            }
            // A continuous bucket forms until actual settlement. A standalone
            // closing print has ts == settled_at and cannot form before it exists.
            let last = grid.iter().rfind(|e| e.settled_at > e.ts).unwrap();
            r.as_of = DateTime::from_timestamp(last.settled_at - 1, 0).unwrap();
            assert_eq!(
                expected(root.root(), &r).unwrap().last().unwrap().state,
                PeriodState::Forming
            );
            r.as_of = DateTime::from_timestamp(last.settled_at, 0).unwrap();
            assert_eq!(
                expected(root.root(), &r).unwrap().last().unwrap().state,
                PeriodState::Closed
            );
            if market != "kr" || tf != "240m" {
                continue;
            }
            let first = grid[0].ts;
            let ts = minutes[0].ts;
            let mut mixed = full(root.root(), &source);
            mixed.bars.remove(&ts);
            mixed.absences.insert(ts, Health::NoTrade);
            provider::normalize(root.root(), &r, &mut mixed).unwrap();
            assert_eq!(
                mixed.bars[&first].volume,
                (groups[&first].0 - 1) as f64 * 10.0
            );
            assert!(!mixed.absences.contains_key(&first));
            let mut absent = full(root.root(), &source);
            absent.bars.remove(&ts);
            provider::normalize(root.root(), &r, &mut absent).unwrap();
            assert_eq!(absent.bars[&first].volume, (groups[&first].0 - 1) as f64 * 10.0);
            assert!(absent.absences.is_empty());
            let mut no_trade = full(root.root(), &source);
            for m in minutes
                .iter()
                .filter(|m| m.ts.div_euclid(step) * step == first)
            {
                no_trade.bars.remove(&m.ts);
                no_trade.absences.insert(m.ts, Health::NoTrade);
            }
            provider::normalize(root.root(), &r, &mut no_trade).unwrap();
            assert!(no_trade.absences.is_empty());
            assert!(!no_trade.bars.contains_key(&first));
        }
    }
}

// Physical KIS 1m page budget; whole-day progress persists across reads.
#[tokio::test]
async fn split_p3b_f1_b4_progressive_large_minutes() {
    use axum::{extract::Query, routing::get, Router};
    use serde_json::{json, Value};
    use std::collections::HashMap as Map;
    let root = FixtureRoot::new();
    let app = Router::new().route(
        "/internal/candle-ingestion/history-cache/:symbol",
        get(|Query(q): Query<Map<String, String>>| async move {
            let d = q["from"].clone();
            let at = q["time"].clone();
            let date = NaiveDate::parse_from_str(&d, "%Y%m%d").unwrap();
            let mut rows = Vec::<Value>::new();
            if date.weekday().num_days_from_monday() < 5 {
                // 15:30 closing print + 15:19..09:00 continuous (descending)
                let mut times = vec!["153000".to_string()];
                for m in (0..380).rev() {
                    let t = 9 * 60 + m;
                    times.push(format!("{:02}{:02}00", t / 60, t % 60));
                }
                for t in times.into_iter().filter(|t| *t <= at).take(120) {
                    rows.push(json!({"stck_bsop_date":d,"stck_cntg_hour":t,"stck_oprc":"100","stck_hgpr":"101","stck_lwpr":"99","stck_prpr":"100","cntg_vol":"10"}));
                }
            }
            axum::Json(json!({"rt_cd":"0","output2":rows}))
        }),
    );
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let base = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    for tf in ["60m", "120m", "240m"] {
        let as_of: DateTime<Utc> = "2026-10-03T00:00:00Z".parse().unwrap();
        let to = NaiveDate::from_ymd_opt(2026, 10, 2).unwrap();
        let mut r = request(tf);
        // Cache progress fixture covers more than 200 bars even at 240m.
        r.from = to - chrono::Duration::days(170);
        r.to = to;
        r.as_of = as_of;
        r.min_bars = 200;
        let mut p = BrokerProvider {
            http: provider::PAGE_HTTP.clone(),
            gateway: base.clone(),
            coordinator: None,
            deadline: None,
        };
        let mut previous_cursor = None;
        let mut completed = false;
        for cycle in 0..10 {
            let response = read_for_consumer(root.root(), &r, &mut p, true)
                .await
                .unwrap();
            assert!(response.provider_calls <= 128);
            let saved = load(&root.path(&r.key), &r.key).unwrap().unwrap();
            println!(
                "B4 {tf} cycle={cycle} health={:?} calls={} saved={} cursor={:?}",
                response.health,
                response.provider_calls,
                saved.bars.len(),
                saved.pending_before
            );
            if response.health == Health::Healthy {
                assert!(cycle > 0);
                assert!(response.bars.len() >= r.min_bars);
                assert!(!response.block_new_buy);
                completed = true;
                break;
            }
            assert_eq!(
                response.reason.as_deref(),
                Some("history_call_budget_exhausted")
            );
            assert!(response.block_new_buy && !saved.bars.is_empty());
            if saved.pending_before.is_none() {
                assert_eq!(saved.bars.len(), MAX_BARS);
                assert!(!response.verified);
                continue; // next read checks the tail without pretending this capped walk finished
            }
            let cursor = saved.pending_before.unwrap();
            if let Some(previous) = previous_cursor {
                assert!(cursor < previous);
            }
            previous_cursor = Some(cursor);
        }
        assert!(completed, "{tf} must finish across evaluations");
    }
    server.abort();
}

#[tokio::test]
async fn split_p3b_f1_b1_calendar_horizon() {
    let root = FixtureRoot::new();
    let mut entries = Vec::new();
    let mut date = NaiveDate::from_ymd_opt(2026, 1, 1).unwrap();
    while date <= NaiveDate::from_ymd_opt(2027, 12, 31).unwrap() {
        entries.push(if date.weekday().num_days_from_monday() < 5 {
            crate::candle_expectations::tests::ordinary("kr", "krx", date)
        } else {
            crate::candle_expectations::tests::entry(
                "kr",
                "krx",
                date,
                crate::candle_expectations::CalendarState::ConfirmedClosed,
            )
        });
        date = date.succ_opt().unwrap();
    }
    crate::wts_calendar::write_fixture(&root.root, entries);
    for tf in ["D", "W", "M"] {
        let mut r = request(tf);
        r.min_bars = 200;
        r.from = r.to
            - chrono::Duration::days(match tf {
                "W" => 1500,
                "M" => 3650,
                _ => 400,
            });
        assert!(r.from < NaiveDate::from_ymd_opt(2026, 1, 1).unwrap());
        // A shorter prior request may already cover all verified calendar dates.
        // Increasing warmup must still fetch the older provider-only prefix.
        let mut warm = r.clone();
        warm.from = continuity_start(root.root(), &r).unwrap();
        let seeded = read_for_consumer(
            root.root(),
            &warm,
            &mut Fixture::new(vec![Ok(full(root.root(), &warm))]),
            true,
        )
        .await
        .unwrap();
        assert_eq!(seeded.health, Health::Gap);
        let mut b = full(root.root(), &r);
        let old_ts = NaiveDate::from_ymd_opt(2025, 12, 26)
            .unwrap()
            .and_hms_opt(0, 0, 0)
            .unwrap()
            .and_utc()
            .timestamp();
        b.bars.insert(old_ts, candle(old_ts, 88.0));
        b.row_received.insert(old_ts, r.as_of);
        let mut provider = Fixture::new(vec![Ok(b)]);
        let response = read_for_consumer(root.root(), &r, &mut provider, true)
            .await
            .unwrap();
        assert!(
            provider.requests[0].from <= r.from,
            "{tf}: enlarged range must be fetched"
        );
        assert_eq!(
            response.health,
            Health::Gap,
            "{tf}: {:?}",
            response.reason
        );
        assert!(response.block_new_buy && response.bars.len() < r.min_bars);
        assert!(response
            .bars
            .iter()
            .any(|b| b.candle == candle(old_ts, 88.0)));
        assert!(response.continuity.iter().any(|c| c.ts == old_ts));
        assert_eq!(response.continuity_from, None);
        println!(
            "B1 {tf} bars={} continuity_from={:?}",
            response.bars.len(),
            response.continuity_from
        );
    }
}

#[tokio::test]
async fn split_p3b_f1_b2_listing_and_insufficient_warmup() {
    let root = FixtureRoot::new();
    let mut r = request("D");
    r.from = NaiveDate::from_ymd_opt(2026, 1, 1).unwrap();
    r.min_bars = 200;
    let mut b = full(root.root(), &r);
    let listed = NaiveDate::from_ymd_opt(2026, 6, 4)
        .unwrap()
        .and_hms_opt(0, 0, 0)
        .unwrap()
        .and_utc()
        .timestamp();
    b.bars.retain(|ts, _| *ts >= listed);
    let response = read_for_consumer(root.root(), &r, &mut Fixture::new(vec![Ok(b)]), true)
        .await
        .unwrap();
    assert_eq!(response.health, Health::Gap);
    assert!(response.block_new_buy && response.bars.len() < r.min_bars);
    assert!(response
        .continuity
        .iter()
        .all(|c| c.ts >= listed && c.state == Health::Healthy));
    let condition =
        crate::dsl::parse_condition("close > sma(200)", crate::dsl::Logic::And).unwrap();
    let candles: Vec<_> = response.bars.iter().map(|b| b.candle).collect();
    assert!(matches!(
        crate::strategy::evaluate_staged("005930", &candles, Some(&condition), None, None, 0)
            .action,
        crate::strategy::Action::Hold
    ));
    // Actual warmup depth remains insufficient after removing an interior row.
    let mut b = full(root.root(), &r);
    b.bars.retain(|ts, _| *ts >= listed);
    let hole = *b.bars.keys().nth(2).unwrap();
    b.bars.remove(&hole);
    discard(&root.path(&r.key)).unwrap();
    let gap = read_for_consumer(root.root(), &r, &mut Fixture::new(vec![Ok(b)]), true)
        .await
        .unwrap();
    assert_eq!(gap.health, Health::Gap);
    assert!(gap.block_new_buy);
}

#[tokio::test]
async fn split_p3b_f4_b1_calendar_prefix_and_progress() {
    let root = FixtureRoot::new();
    let mut entries = Vec::new();
    let mut date = NaiveDate::from_ymd_opt(2026, 1, 1).unwrap();
    while date <= NaiveDate::from_ymd_opt(2027, 12, 31).unwrap() {
        for (market, venue) in [("kr", "krx"), ("us", "regular")] {
            entries.push(if date.weekday().num_days_from_monday() < 5 {
                crate::candle_expectations::tests::ordinary(market, venue, date)
            } else {
                crate::candle_expectations::tests::entry(
                    market,
                    venue,
                    date,
                    crate::candle_expectations::CalendarState::ConfirmedClosed,
                )
            });
        }
        date = date.succ_opt().unwrap();
    }
    crate::wts_calendar::write_fixture(&root.root, entries);
    for (market, tf) in [("kr", "60m"), ("kr", "120m"), ("kr", "240m"), ("us", "60m")] {
        let mut r = request(tf);
        if market == "us" {
            r.key.market = "us".into();
            r.key.axis = "NAS".into();
            r.key.symbol = "AAPL".into();
            r.key.session = "regular".into();
        }
        r.from = r.to - chrono::Duration::days(400);
        // Prove progressive loading starts, without forging pre-calendar aggregates.
        let mut p = Fixture::new(vec![Ok(Batch {
            pending_before: Some(r.to),
            ..Batch::default()
        })]);
        let response = read_for_consumer(root.root(), &r, &mut p, true)
            .await
            .unwrap();
        assert_eq!(p.requests.len(), 1);
        assert_eq!(p.requests[0].from, r.from, "calendar coverage cannot shorten the request");
        assert_eq!(
            response.reason.as_deref(),
            Some("history_backfill_in_progress")
        );
        println!(
            "F4 B1 {market}/{tf}: from={} continuity_from={:?} progressive=true",
            r.from,
            response.continuity_from
        );
    }
    // Native 1m storage preserves every received row; only the trading input is capped to 2,048.
    let mut r = request("1m");
    r.to = NaiveDate::from_ymd_opt(2026, 1, 1).unwrap();
    r.from = r.to - chrono::Duration::days(30);
    r.as_of = "2026-01-01T23:00:00Z".parse().unwrap();
    let mut batch = full(root.root(), &r);
    let prefix_end = "2025-12-31T06:00:00Z"
        .parse::<DateTime<Utc>>()
        .unwrap()
        .timestamp();
    for i in 0..2048 {
        let ts = prefix_end - i * 60;
        batch.bars.insert(ts, candle(ts, 123.0));
        batch.row_received.insert(ts, r.as_of);
    }
    let received: Vec<_> = batch.bars.values().copied().collect();
    let mut all=received.clone();
    all.drain(..all.len() - MAX_BARS);
    let mut p = Fixture::new(vec![Ok(batch)]);
    let result = read_for_consumer(root.root(), &r, &mut p, true)
        .await
        .unwrap();
    assert_eq!(result.health, Health::Healthy);
    assert_eq!(result.continuity_from, None);
    assert_eq!(
        result.bars.iter().map(|b| b.candle).collect::<Vec<_>>(),
        all
    );
    assert_eq!(load(&root.path(&r.key),&r.key).unwrap().unwrap().bars,received,"storage must not truncate the received source window");
}

#[tokio::test]
async fn split_p3b_f5_pre_calendar_higher_minutes() {
    let root = FixtureRoot::new();
    // Freeze a pre-split aggregate example, including a missing source minute:
    // the prefix groups observations; it does not claim calendar continuity.
    let ts = "2025-12-31T00:00:00Z"
        .parse::<DateTime<Utc>>()
        .unwrap()
        .timestamp();
    let sample = [
        candle(ts + 60, 100.0),
        candle(ts + 180, 105.0),
        candle(ts + 14400, 90.0),
    ];
    assert_eq!(
        crate::candle_time::aggregate_minute_bars(&sample, 240),
        vec![
            Candle::new(ts, 100.0, 106.0, 99.0, 105.0, 20.0),
            candle(ts + 14400, 90.0),
        ]
    );

    // Build KR 1m and US direct 60m observations using a deeper fixture calendar.
    // The cache under test will only have the operational 2026–2027 calendar.
    let snapshot = crate::wts_calendar::load(root.root()).unwrap();
    let engine = ExpectationEngine::with_calendar(
        WtsCalendar(snapshot),
        &crate::calendar_contract::contract_dir(),
        0,
    )
    .unwrap();
    let mut sources = Vec::new();
    for (market, tf) in [("kr", "60m"), ("kr", "120m"), ("kr", "240m"), ("us", "60m")] {
        let mut r = request(tf);
        if market == "us" {
            r.key.market = "us".into();
            r.key.axis = "NAS".into();
            r.key.symbol = "AAPL".into();
            r.key.session = "regular".into();
        }
        r.from = r.to - chrono::Duration::days(400);
        r.min_bars = 500;
        let mut batch = Batch::default();
        let mut day = r.from;
        while day <= r.to {
            if let SlotOutcome::Available { slots, .. } =
                engine.expected_slots(&r.key.session, day, "1m").unwrap()
            {
                for slot in slots {
                    let price = 100.0 + slot.ts.rem_euclid(17) as f64;
                    if market == "kr" {
                        batch.bars.insert(slot.ts, candle(slot.ts, price));
                    } else if slot.ts.rem_euclid(3600) == 0 {
                        // LS 60m fixtures start at whole ET hours in the selected session.
                        batch.bars.insert(slot.ts, Candle::new(slot.ts, price, price + 2., price - 1., price + 1., 37.));
                    }
                }
            }
            day = day.succ_opt().unwrap();
        }
        let input = batch.bars.values().copied().collect::<Vec<_>>();
        let supplied = if market == "kr" {
            crate::candle_time::aggregate_minute_bars(
                &input,
                crate::candle_time::minute_ncnt(tf).unwrap(),
            )
        } else {
            input
        };
        // Include an extended-hours LS row: it must not warm up regular hours.
        if market == "us" {
            let outside = "2025-12-31T22:00:00Z"
                .parse::<DateTime<Utc>>()
                .unwrap()
                .timestamp();
            batch.bars.insert(outside, candle(outside, 9999.0));
        }
        sources.push((r, batch, supplied));
    }
    drop(engine);
    let first = NaiveDate::from_ymd_opt(2026, 1, 1).unwrap();
    let mut entries = Vec::new();
    let mut day = first;
    while day <= NaiveDate::from_ymd_opt(2027, 12, 31).unwrap() {
        for (market, venue) in [("kr", "krx"), ("us", "regular")] {
            entries.push(if day.weekday().num_days_from_monday() < 5 {
                crate::candle_expectations::tests::ordinary(market, venue, day)
            } else {
                crate::candle_expectations::tests::entry(
                    market,
                    venue,
                    day,
                    crate::candle_expectations::CalendarState::ConfirmedClosed,
                )
            });
        }
        day = day.succ_opt().unwrap();
    }
    crate::wts_calendar::write_fixture(&root.root, entries);
    for (r, batch, supplied) in sources {
        let mut p = Fixture::new(vec![Ok(Batch {
            bars: batch.bars.clone(),
            ..Batch::default()
        })]);
        let response = read_for_consumer(root.root(), &r, &mut p, true)
            .await
            .unwrap();
        assert_eq!(
            response.health,
            Health::Healthy,
            "{}/{}, {:?}",
            r.key.market,
            r.key.timeframe,
            response.reason
        );
        assert!(!response.block_new_buy && !response.block_additional_entry);
        assert_eq!((response.provider_calls, p.requests.len()), (1, 1));
        assert_eq!(p.requests[0].from, r.from);
        assert_eq!(p.requests[0].key.timeframe, r.key.timeframe);
        assert_eq!(response.continuity_from, None);
        assert!(response.continuity.iter().any(|c| provider::bar_date(&r.key, c.ts).unwrap() < first));
        let wanted = &supplied[supplied.len().saturating_sub(MAX_BARS)..];
        assert_eq!(
            response.bars.iter().map(|b| b.candle).collect::<Vec<_>>(),
            wanted
        );
        assert_eq!(
            load(&root.path(&r.key), &r.key).unwrap().unwrap().bars,
            wanted
        );
        println!(
            "F5 {}/{}: from={} bars={} supplied={} continuity_from={} entry=true",
            r.key.market,
            r.key.timeframe,
            r.from,
            response.bars.len(),
            supplied.len(),
            first
        );
        if r.key.timeframe == "240m" {
            // A provider with no older observations cannot meet warmup depth.
            discard(&root.path(&r.key)).unwrap();
            let mut shallow = batch;
            shallow
                .bars
                .retain(|ts, _| provider::bar_date(&r.key, *ts).unwrap() >= first);
            let blocked =
                read_for_consumer(root.root(), &r, &mut Fixture::new(vec![Ok(shallow)]), true)
                    .await
                    .unwrap();
            assert!(blocked.block_new_buy && blocked.block_additional_entry);
            assert_eq!(
                blocked.reason.as_deref(),
                Some("insufficient_closed_history")
            );
            println!(
                "F5 shallow KR/240m: bars={} required={} reason={:?}",
                blocked.bars.len(),
                r.min_bars,
                blocked.reason
            );
        }
    }
}

// UI-059 replay of the read-only KIS 2026-10-13 response (public index OHLCV).
// A fresh isolated cache must cover today without demanding yesterday's prefix.
#[tokio::test]
async fn p8_r3c_native_index_five_minutes_keeps_received_rows() {
    use axum::{extract::OriginalUri, routing::get, Router};
    let original: serde_json::Value =
        serde_json::from_str(include_str!("tests/fixtures/p8-kospi-5m.json")).unwrap();
    for missing in [false, true] {
        let mut payload = original.clone();
        if missing {
            payload["output2"].as_array_mut().unwrap().retain(|row| {
                row["stck_bsop_date"] != "20261013" || row["stck_cntg_hour"] != "100000"
            });
        }
        let app = Router::new().route(
            "/internal/candle-ingestion/history-cache/:symbol",
            get(move |OriginalUri(uri): OriginalUri| {
                assert!(uri.to_string().contains("period=5m"), "{uri}");
                let payload = payload.clone();
                async move { Json(payload) }
            }),
        );
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let base = format!("http://{}", listener.local_addr().unwrap());
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
        let root = FixtureRoot::new();
        let mut r = request("5m");
        r.key.symbol = "0001".into();
        r.key.adjusted = true;
        r.from = "2026-10-13".parse().unwrap();
        r.to = r.from;
        r.as_of = "2026-10-13T11:40:00Z".parse().unwrap();
        r.min_bars = 1;
        let mut p = BrokerProvider {
            http: provider::PAGE_HTTP.clone(),
            gateway: base,
            coordinator: None,
            deadline: None,
        };
        let result = read(root.root(), &r, &mut p).await.unwrap();
        server.abort();
        let _ = server.await;
        assert!(result.verified);
        assert_eq!(result.provider_calls, 1);
        assert_eq!(result.health, Health::Healthy);
        // Every expected calendar slot, including the opening and closing bar,
        // has the provider's original timestamp and unmodified OHLCV.
        let grid = expected(root.root(), &r).unwrap();
        assert_eq!(result.bars.len(), original["output2"].as_array().unwrap().iter()
            .filter(|row| row["stck_bsop_date"] == "20261013").count() - usize::from(missing));
        for bar in &result.bars {
            let local = DateTime::from_timestamp(bar.candle.ts, 0)
                .unwrap()
                .with_timezone(&chrono_tz::Asia::Seoul);
            assert_eq!(local.format("%Y%m%d").to_string(), "20261013");
            let clock = local.format("%H%M%S").to_string();
            let row = original["output2"]
                .as_array()
                .unwrap()
                .iter()
                .find(|row| row["stck_bsop_date"] == "20261013" && row["stck_cntg_hour"] == clock)
                .unwrap();
            assert_eq!(
                bar.candle.close,
                row["bstp_nmix_prpr"]
                    .as_str()
                    .unwrap()
                    .parse::<f64>()
                    .unwrap()
            );
            assert_eq!(
                bar.candle.volume,
                row["cntg_vol"].as_str().unwrap().parse::<f64>().unwrap()
            );
        }
        println!(
            "UI-059 missing={missing}: health={:?}, bars={}, slots={}",
            result.health,
            result.bars.len(),
            grid.len()
        );
    }
}

#[tokio::test]
async fn live2_f1_new_listing_prefix_is_normal_and_warm_read_only_fetches_tail() {
    let root = FixtureRoot::new();
    let r = request("D");
    let listing = "2026-09-30".parse::<NaiveDate>().unwrap().and_hms_opt(0,0,0).unwrap().and_utc().timestamp();
    let supply = || { let mut b = full(root.root(), &r); b.bars.retain(|ts,_| *ts >= listing); b };
    let mut p = Fixture::new(vec![Ok(supply()), Ok(supply()), Ok(supply())]);
    let first = read(root.root(), &r, &mut p).await.unwrap();
    assert_eq!(first.health, Health::Healthy);
    assert_eq!(first.bars.len(), 3);
    assert!(first.continuity.iter().all(|c| c.ts >= listing && c.state == Health::Healthy));
    let second = read(root.root(), &r, &mut p).await.unwrap();
    assert_eq!(second.health, Health::Healthy);
    assert_eq!(second.provider_calls, 1);
    assert_eq!(p.requests[1].from.to_string(), "2026-10-01");
    let mut wider = r.clone(); wider.from = "2026-09-25".parse().unwrap();
    read(root.root(), &wider, &mut p).await.unwrap();
    assert_eq!(p.requests[2].from, wider.from, "unqueried prefix must be fetched");
}

// WTS-MINUTE-OPUS: Coway 021240/UN 2026-11-04 first traded at 08:18, after the
// 08:00 opening. KIS pages include the row at cursor+1s, so the last page
// (cursor 08:17:59) is only the 08:18:00 overlap row. That ended the walk only
// before the opening and otherwise failed every request as invalid (HTTP 502).
#[tokio::test]
async fn wts_minute_kis_late_first_trade_ends_walk() {
    use axum::{extract::Query, routing::get, Router};
    // Row times observed from the real 1-row last page, plus later rows.
    let times = ["081800", "081900", "082300", "082500", "083100"];
    let app = Router::new().route("/internal/candle-ingestion/history-cache/:symbol", get(
        move |Query(q): Query<std::collections::HashMap<String, String>>| async move {
            // Rows at or before cursor+1s, newest first, 2 per page.
            let secs = |t: &str| t[..2].parse::<u32>().unwrap() * 3600
                + t[2..4].parse::<u32>().unwrap() * 60 + t[4..].parse::<u32>().unwrap();
            let at = secs(&q["time"]) + 1;
            let rows: Vec<_> = times.iter().rev()
                .filter(|t| secs(t) <= at)
                .take(2).map(|t| serde_json::json!({
                    "stck_bsop_date":"20261104", "stck_cntg_hour":t, "stck_oprc":"106700",
                    "stck_hgpr":"106700", "stck_lwpr":"106600", "stck_prpr":"106600", "cntg_vol":"5"
                })).collect();
            Json(serde_json::json!({"rt_cd":"0", "output2":rows}))
        }));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let mut p = BrokerProvider { http: provider::PAGE_HTTP.clone(), gateway: format!("http://{}", listener.local_addr().unwrap()), coordinator:None, deadline:None };
    let server = tokio::spawn(async move { axum::serve(listener,app).await.unwrap() });
    let mut r = request("1m"); r.key.axis = "UN".into(); r.key.session = "UN".into();
    r.from = "2026-11-04".parse().unwrap(); r.to = r.from;
    let mut calls=0;
    let batch = p.fetch(&r,&mut calls).await.unwrap_or_else(|e| panic!("{}", e.reason));
    assert_eq!(batch.bars.len(), times.len());
    assert!(batch.completed_minute_days.contains(&r.from));
    // 083100+082500, 082500+082300, 082300+081900, 081900+081800, 081800 alone.
    assert_eq!(calls, 5);
    server.abort();
}


// RV-WTS-MINUTE-OPUS B1: only the single cursor+1s boundary overlap ends a
// day. A repeated full page or a repeated non-adjacent row is still invalid.
#[tokio::test]
async fn wts_minute_kis_repeated_pages_stay_invalid() {
    use axum::{extract::Query, routing::get, Router};
    let row = |t: &str| serde_json::json!({
        "stck_bsop_date":"20261104", "stck_cntg_hour":t, "stck_oprc":"102800",
        "stck_hgpr":"102800", "stck_lwpr":"102800", "stck_prpr":"102800", "cntg_vol":"3"
    });
    let page = vec![row("195700"), row("150000"), row("143700")];
    // Full page: every cursor gets the first page again (cursor 14:36:59).
    // Non-adjacent: cursor 14:36:59 gets only the already-seen 19:57 row.
    for full in [true, false] {
        let (page, single) = (page.clone(), page[0].clone());
        let app = Router::new().route("/internal/candle-ingestion/history-cache/:symbol", get(
            move |Query(q): Query<std::collections::HashMap<String, String>>| {
                let rows = if full || q["time"] == "235959" { page.clone() } else { vec![single.clone()] };
                async move { Json(serde_json::json!({"rt_cd":"0", "output2":rows})) }
            }));
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let mut p = BrokerProvider { http: provider::PAGE_HTTP.clone(), gateway: format!("http://{}", listener.local_addr().unwrap()), coordinator:None, deadline:None };
        let server = tokio::spawn(async move { axum::serve(listener,app).await.unwrap() });
        let mut r = request("1m"); r.key.axis = "UN".into(); r.key.session = "UN".into();
        r.from = "2026-11-04".parse().unwrap(); r.to = r.from;
        let mut calls=0;
        assert_eq!(p.fetch(&r,&mut calls).await.unwrap().failure.map(|e| e.reason),
            Some("provider_response_invalid"), "full={full}");
        assert_eq!(calls, 2);
        server.abort();
    }
}

#[tokio::test]
async fn live2_f2_kis_calendar_opening_and_multiday_watch_window() {
    use axum::{extract::Query, routing::get, Router};
    let app = Router::new().route("/internal/candle-ingestion/history-cache/:symbol", get(
        |Query(q): Query<std::collections::HashMap<String, String>>| async move {
            let clock = match q["to"].as_str() { "20260102" => "100000", "20251113" => "100030", _ => "080000" };
            Json(serde_json::json!({"rt_cd":"0", "output2":[{
                "stck_bsop_date":q["to"], "stck_cntg_hour":clock,
                "stck_oprc":"100", "stck_hgpr":"101", "stck_lwpr":"99", "stck_prpr":"100", "cntg_vol":"10"
            }]}))
        }));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let mut p = BrokerProvider { http: provider::PAGE_HTTP.clone(),
        gateway: format!("http://{}", listener.local_addr().unwrap()), coordinator: None,
        deadline: Some(tokio::time::Instant::now() + std::time::Duration::from_secs(10)) };
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    // NX's two-day request exercises the same page walker used by watch bots.
    // Each day's first row (delayed 10:00/10:00:30 openings included) ends
    // that day's walk independently of any opening time.
    for (axis, from, to, count, first) in [
        ("J", "2026-01-02", "2026-01-02", 1, "2026-01-02T10:00:00+09:00"),
        ("NX", "2025-11-13", "2025-11-14", 2, "2025-11-13T10:00:30+09:00"),
        ("NX", "2026-11-19", "2026-11-19", 1, "2026-11-19T08:00:00+09:00"),
        ("NX", "2025-03-24", "2025-03-24", 1, "2025-03-24T08:00:00+09:00"),
    ] {
        let mut r = request("1m"); r.key.axis = axis.into(); r.key.session = axis.into();
        r.from = from.parse().unwrap(); r.to = to.parse().unwrap();
        let mut calls = 0;
        let batch = p.fetch(&r, &mut calls).await.unwrap_or_else(|e| panic!("{axis} {from}: {}", e.reason));
        assert_eq!(batch.bars.len(), count);
        assert_eq!(calls, count * 2);
        assert_eq!(*batch.bars.keys().next().unwrap(), DateTime::parse_from_rfc3339(first).unwrap().timestamp());
        assert!(batch.pending_before.is_none());
    }
    server.abort();
}

// LIVE4-R1: a held minute fetch must not queue unrelated daily work. A request
// for the identical cache key still waits, and cancellation releases ownership.
#[tokio::test]
async fn live4_history_ownership_is_per_coordinate() {
    let _logging = tracing::subscriber::set_default(tracing_subscriber::fmt().with_ansi(false).with_max_level(tracing::Level::INFO).finish());
    struct Held { entered: Arc<tokio::sync::Notify>, release: Arc<tokio::sync::Notify> }
    impl Provider for Held {
        async fn fetch(&mut self, _: &Request, calls: &mut usize) -> std::result::Result<Batch, Failure> {
            *calls += 1;
            self.entered.notify_one();
            self.release.notified().await;
            Err(Failure { health: Health::QueryFailed, reason: "fixture_release" })
        }
    }
    let root = FixtureRoot::new();
    let entered = Arc::new(tokio::sync::Notify::new());
    let release = Arc::new(tokio::sync::Notify::new());
    let mut minute = request("3m");
    minute.from = minute.to;
    let mut held = Held { entered: entered.clone(), release: release.clone() };
    let slow = read(root.root(), &minute, &mut held);
    let independent = async {
        entered.notified().await;
        let mut same = Fixture::new(vec![]);
        assert!(tokio::time::timeout(std::time::Duration::from_millis(20),
            read(root.root(), &minute, &mut same)).await.is_err());
        assert!(same.requests.is_empty(), "same coordinate must serialize");
        let daily = request("D");
        let mut p = Fixture::new(vec![Ok(full(root.root(), &daily))]);
        let result = tokio::time::timeout(std::time::Duration::from_secs(2),
            read(root.root(), &daily, &mut p)).await.expect("daily queued behind minute fetch").unwrap();
        assert!(result.verified);
        release.notify_one();
    };
    let (slow, ()) = tokio::join!(slow, independent);
    assert_eq!(slow.unwrap().health, Health::QueryFailed);
    let mut p = Fixture::new(vec![Ok(full(root.root(), &minute))]);
    assert!(read(root.root(), &minute, &mut p).await.unwrap().verified);
}

#[tokio::test]
async fn live4_krx_provider_values_survive_legacy_finality_version() {
    let root = FixtureRoot::new();
    let mut r = request("D");
    r.from = "2026-10-19".parse().unwrap();
    r.to = "2026-10-23".parse().unwrap();
    r.as_of = "2026-10-25T12:00:00Z".parse().unwrap();
    let early = full(root.root(), &r);
    let latest = *early.bars.last_key_value().unwrap().0;
    let original = early.bars[&latest];
    let mut p = Fixture::new(vec![Ok(early)]);
    let provisional = read(root.root(), &r, &mut p).await.unwrap();
    assert_eq!(provisional.bars.last().unwrap().state, PeriodState::Closed);
    assert!(!provisional.bars.last().unwrap().current_bar, "weekend is not a live Friday bar");
    assert_eq!(provisional.bars.last().unwrap().settlement_at, latest + 21*3600);
    assert!(load(&root.path(&r.key), &r.key).unwrap().unwrap().bars.iter().any(|b| b.ts == latest));
    r.as_of = "2026-10-26T11:10:00Z".parse().unwrap();
    let mut stale = full(root.root(), &r);
    let receipt = "2026-10-26T11:09:59Z".parse().unwrap();
    stale.received_at = Some(receipt);
    stale.row_received = stale.bars.keys().map(|ts| (*ts, receipt)).collect();
    let mut p = Fixture::new(vec![Ok(stale)]);
    let unchanged = read(root.root(), &r, &mut p).await.unwrap();
    assert_eq!(unchanged.bars.last().unwrap().state, PeriodState::Closed);
    let mut p = Fixture::new(vec![Ok(full(root.root(), &r))]);
    let confirmed = read(root.root(), &r, &mut p).await.unwrap();
    assert_eq!(confirmed.bars.last().unwrap().state, PeriodState::Closed);
    assert_eq!(confirmed.bars.last().unwrap().candle, original, "OHLCV must not be rewritten");
    let mut legacy = load(&root.path(&r.key), &r.key).unwrap().unwrap();
    legacy.krx_finality_version = 0;
    save(&root.root.join("history-cache"), &root.path(&r.key), &legacy).unwrap();
    let mut p = Fixture::new(vec![Err(Failure { health: Health::QueryFailed, reason: "fixture_failure" })]);
    let failure = read(root.root(), &r, &mut p).await.unwrap();
    assert!(!failure.discarded);
    assert_eq!(failure.bars.iter().map(|b| b.candle).collect::<Vec<_>>(), legacy.bars);
    assert_eq!(load(&root.path(&r.key), &r.key).unwrap().unwrap().bars, legacy.bars);
    // Pre-launch history is archived even before admitted calendar coverage.
    r.from = "2015-12-30".parse().unwrap();
    let mut older = full(root.root(), &r);
    let ts = r.from.and_hms_opt(0, 0, 0).unwrap().and_utc().timestamp();
    older.bars.insert(ts, candle(ts, 90.));
    older.row_received.insert(ts, r.as_of);
    // A failure with no received rows does not persist a synthetic pending
    // cursor. The recovery therefore reads the complete requested range once.
    let mut p = Fixture::new(vec![Ok(older)]);
    let result = read(root.root(), &r, &mut p).await.unwrap();
    assert_eq!(p.requests.len(), 1);
    assert_eq!(p.requests[0].from, r.from);
    assert_eq!(p.requests[0].to, r.to);
    assert_eq!(result.bars[0].candle.close, 90.0);
    assert_eq!(result.bars[0].state, PeriodState::Closed);
    assert_eq!(result.bars[0].candle.ts, ts);
    assert!(load(&root.path(&r.key), &r.key).unwrap().unwrap().bars.iter().any(|b| b.ts == ts));
}


#[tokio::test]
async fn live4_kis_weekly_fifty_row_pages_cover_boundaries() {
    use axum::{extract::Query, routing::get, Router};
    use serde_json::json;
    let root = FixtureRoot::new();
    let mut r = request("W"); r.key.symbol = "0001".into();
    r.from = "2025-01-08".parse().unwrap(); r.to = "2026-10-27".parse().unwrap();
    r.as_of = "2026-10-27T00:00:00Z".parse().unwrap(); r.min_bars = 1;
    let ex = expected(root.root(), &r).unwrap();
    let rows: Vec<_> = ex.iter().map(|e| {
        let monday = crate::candle_expectations::Timeframe::W.bounds(e.date).unwrap().0;
        json!({"stck_bsop_date":monday.format("%Y%m%d").to_string(),
            "bstp_nmix_oprc":"100", "bstp_nmix_hgpr":"101", "bstp_nmix_lwpr":"99", "bstp_nmix_prpr":"100", "acml_vol":"10"})
    }).collect();
    let app = Router::new().route("/internal/candle-ingestion/history-cache/:symbol", get(
        move |Query(q): Query<std::collections::HashMap<String,String>>| {
            // Observed KIS format: Monday labels, FROM-inclusive, newest 50.
            let page:Vec<_> = rows.iter().rev().filter(|row| {
                let d=row["stck_bsop_date"].as_str().unwrap();
                d >= q["from"].as_str() && d <= q["to"].as_str()
            }).take(50).cloned().collect();
            async move { Json(json!({"rt_cd":"0", "output2":page})) }
        }));
    let listener=tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let mut p=BrokerProvider {http:provider::PAGE_HTTP.clone(),
        gateway:format!("http://{}",listener.local_addr().unwrap()),coordinator:None,deadline:None};
    let server=tokio::spawn(async move {axum::serve(listener,app).await.unwrap()});
    let result=read(root.root(),&r,&mut p).await.unwrap();
    server.abort();
    assert_eq!(result.health,Health::Healthy);
    let labels=ex.iter().map(|e| crate::candle_expectations::Timeframe::W.bounds(e.date).unwrap().0)
        .filter(|d| *d >= r.from).map(|d| d.and_hms_opt(0,0,0).unwrap().and_utc().timestamp()).collect::<Vec<_>>();
    assert_eq!(result.bars.iter().map(|b| b.candle.ts).collect::<Vec<_>>(),labels);
    assert_eq!(result.provider_calls,2);
    assert_eq!(result.bars.first().unwrap().candle.ts,labels[0]);
    assert_eq!(result.bars.last().unwrap().state,PeriodState::Forming);
}

#[tokio::test]
async fn live4_f1_current_period_is_separate_from_confirmation() {
    let root = FixtureRoot::new();
    let mut r = request("D");
    r.from = "2026-10-22".parse().unwrap();
    r.to = "2026-10-26".parse().unwrap();
    r.as_of = "2026-10-26T00:00:00Z".parse().unwrap();
    let mut p = Fixture::new(vec![Ok(full(root.root(), &r))]);
    let out = read(root.root(), &r, &mut p).await.unwrap();
    let friday = out.bars.iter().find(|b| provider::bar_date(&r.key, b.candle.ts).unwrap().to_string() == "2026-10-23").unwrap();
    assert_eq!(friday.state, PeriodState::Closed);
    assert!(!friday.current_bar);
    let monday = out.bars.last().unwrap();
    assert_eq!(monday.state, PeriodState::Forming);
    assert!(monday.current_bar);
}

#[tokio::test]
async fn wts_minute_control_midday_cancel_fences_pages_storage_and_owner() {
    use axum::{extract::Query, routing::get, Router};
    use serde_json::json;
    use std::{collections::HashMap, future::poll_fn, task::Poll};
    use std::future::Future;
    let root=FixtureRoot::new();let mut r=request("3m");r.from=r.to;
    let calls=Arc::new(AtomicUsize::new(0));let entered=Arc::new(tokio::sync::Notify::new());let release=Arc::new(tokio::sync::Notify::new());
    let (count,seen,unblock)=(calls.clone(),entered.clone(),release.clone());
    let app=Router::new().route("/internal/candle-ingestion/history-cache/:symbol",get(move |Query(q):Query<HashMap<String,String>>|{
        let (count,seen,unblock)=(count.clone(),seen.clone(),unblock.clone());async move {
            assert_eq!(q["owner_id"],"minute-owner");assert!(q.contains_key("deadline_ms"));
            if count.fetch_add(1,Ordering::SeqCst)>0 {seen.notify_one();unblock.notified().await;}
            Json(json!({"rt_cd":"0","output2":[{"stck_bsop_date":q["from"],"stck_cntg_hour":"120000","stck_oprc":"100","stck_hgpr":"101","stck_lwpr":"99","stck_prpr":"100","cntg_vol":"10"}]}))
        }
    }));
    let listener=tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let mut provider=BrokerProvider{http:provider::PAGE_HTTP.clone(),gateway:format!("http://{}",listener.local_addr().unwrap()),coordinator:None,deadline:None};
    let server=tokio::spawn(async move{axum::serve(listener,app).await.unwrap()});
    let wire=|id:&str|{let now=Utc::now().timestamp_millis();control::Control{request_id:id.into(),owner_id:"minute-owner".into(),started_at_ms:now,deadline_ms:now+20_000}};
    let c=wire("midday");
    let work=control::controlled(c.clone(),read(root.root(),&r,&mut provider));tokio::pin!(work);
    tokio::select!{_=entered.notified()=>{},result=&mut work=>panic!("read ended before page boundary: {result:?}")};
    let (result,ack)=tokio::join!(&mut work,control::cancel(Json(c)));
    assert!(result.is_err());assert!(ack.unwrap().0["cancelled"].as_bool().unwrap());
    release.notify_one();tokio::task::yield_now().await;
    assert_eq!(calls.load(Ordering::SeqCst),2,"no page after cancellation ACK");
    let partial = load(&root.path(&r.key), &r.key).unwrap().unwrap();
    assert_eq!(partial.bars.len(), 1);
    assert_eq!((partial.bars[0].close, partial.bars[0].volume), (100.0, 10.0));
    assert!(partial.pending_before.is_some(), "cancelled acquisition cannot certify completion");
    let mut source=r.clone();source.key.timeframe="1m".into();
    let received = full(root.root(), &source);
    let mut full_provider=Fixture::new(vec![Ok(received.clone()), Ok(received)]);
    let next=control::controlled(wire("independent"),read(root.root(),&r,&mut full_provider)).await.unwrap();
    assert!(next.verified && next.health==Health::Healthy,"cancelled owner was not released");
    // Cancel a waiter without touching the independent owner currently holding this key.
    let owner=ownership::owner(root.root(),&r.key).unwrap();let guard=owner.lock().await;
    let mut unused=Fixture::new(vec![]);let c=wire("waiter");
    let waiting=control::controlled(c.clone(),read(root.root(),&r,&mut unused));tokio::pin!(waiting);
    poll_fn(|cx|{assert!(waiting.as_mut().poll(cx).is_pending());Poll::Ready(())}).await;
    let (result,ack)=tokio::join!(&mut waiting,control::cancel(Json(c)));assert!(result.is_err());assert!(ack.is_ok());drop(guard);
    let c=wire("cancel-first");assert!(control::cancel(Json(c.clone())).await.is_ok());
    assert!(control::controlled(c,async{panic!("cancel-first must never execute")}).await.is_err());
    server.abort();
}

#[tokio::test]
async fn wts_notrade_provider_input_never_repairs_official_gaps_or_storage() {
    let root = FixtureRoot::new();
    let mut r = request("3m"); r.from = r.to;
    r.as_of = "2026-10-02T00:10:00Z".parse().unwrap(); r.min_bars = 1;
    let mut base = r.clone(); base.key.timeframe = "1m".into();
    let first = expected(root.root(), &base).unwrap()[0].ts;
    let make = || Batch { bars: [candle(first + 120, 100.0), candle(first + 360, 110.0)].into_iter().map(|c| (c.ts,c)).collect(), completed_minute_days: [r.from].into_iter().collect(), ..Batch::default() };
    let mut incomplete = make(); incomplete.completed_minute_days.clear();
    assert_eq!(minute_display::input(root.root(), &r, &incomplete).unwrap().unwrap().minutes.len(), 2);
    incomplete = make(); incomplete.pending_before = Some(r.from);
    assert_eq!(minute_display::input(root.root(), &r, &incomplete).unwrap().unwrap().minutes.len(), 2);
    let mut p = Fixture::new(vec![Ok(make())]);
    let response = read(root.root(), &r, &mut p).await.unwrap();
    assert!(response.verified && !response.block_new_buy);
    assert_eq!(response.health, Health::Healthy);
    assert_eq!(response.bars.iter().map(|b| b.candle).collect::<Vec<_>>(),
        vec![candle(first,100.0),candle(first+360,110.0)]);
    let input = response.minute_display.unwrap();
    assert_eq!(input.minutes.len(), 2, "provider input contains received rows only");
    assert_eq!(input.sessions[0].first_trade_ts, Some(first + 120));
    assert_eq!(input.sessions[0].window_start, first);
    assert!(input.sessions[0].pagination_complete);
    let wire = serde_json::to_value(&input).unwrap();
    let shared: crate::chart_observation::ObservationWindow = serde_json::from_value(wire["sessions"][0].clone()).unwrap();
    assert_eq!(shared, input.sessions[0]);
    let saved = load(&Path::new(root.root()).join("history-cache").join(format!("{}.json",r.key.file_id().unwrap())), &r.key).unwrap().unwrap();
    assert_eq!(saved.bars, response.bars.iter().map(|b| b.candle).collect::<Vec<_>>());
    let mut empty = make(); empty.bars.clear();
    let input = minute_display::input(root.root(), &r, &empty).unwrap().unwrap();
    assert!(input.minutes.is_empty());
    assert!(input.sessions.iter().all(|s| s.first_trade_ts.is_none()));
}
