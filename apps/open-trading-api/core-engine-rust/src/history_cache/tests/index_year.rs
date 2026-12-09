use super::*;
use serde_json::{json, Value};

fn fixture() -> Value {
    serde_json::from_str(include_str!(
        "../../../../../../contracts/strategy/fixtures/F14-index-year.json"
    ))
    .unwrap()
}

fn candle(row: &Value) -> Candle {
    let v = &row["ohlcv"];
    Candle::new(
        row["ts"].as_i64().unwrap(),
        v[0].as_f64().unwrap(),
        v[1].as_f64().unwrap(),
        v[2].as_f64().unwrap(),
        v[3].as_f64().unwrap(),
        v[4].as_f64().unwrap(),
    )
}

/// Value-only view for the price-contribution tests; the missing-month count has its own test.
fn received_years(rows: &[Candle]) -> Result<Vec<Candle>, String> {
    super::received_years(rows, (2100, 1))
        .map(|years| years.into_iter().map(|(candle, _)| candle).collect())
}

fn request() -> Request {
    Request {
        key: Key {
            market: "us".into(),
            axis: "SPI".into(),
            symbol: "SPI@SPX".into(),
            timeframe: "Y".into(),
            adjusted: true,
            session: "regular".into(),
        },
        from: "2022-01-01".parse().unwrap(),
        to: "2024-12-31".parse().unwrap(),
        as_of: DateTime::from_timestamp(fixture()["as_of"].as_i64().unwrap(), 0).unwrap(),
        min_bars: 3,
    }
}

struct MonthlyFixture {
    rows: Vec<Candle>,
    verified: bool,
}
impl provider::Provider for MonthlyFixture {
    async fn fetch(
        &mut self,
        r: &Request,
        calls: &mut usize,
    ) -> Result<provider::Batch, provider::Failure> {
        assert_eq!(r.key.timeframe, "M");
        assert_eq!(r.key.symbol, "SPI@SPX");
        assert!(r.key.adjusted);
        assert_eq!((r.from.month(), r.from.day()), (1, 1));
        assert_eq!((r.to.month(), r.to.day()), (12, 31));
        *calls += 1;
        Ok(provider::Batch {
            bars: self.rows.iter().map(|c| (c.ts, *c)).collect(),
            confirmed_index_months: self.verified.then(|| (r.key.clone(), self.rows.clone())),
            ..Default::default()
        })
    }
}

#[tokio::test]
async fn f14_cache_years_and_required_errors() {
    let _guard = lock_owner_tests();
    let f = fixture();
    let rows: Vec<_> = f["months"].as_array().unwrap().iter().map(candle).collect();
    let expected: Vec<_> = f["expected"]
        .as_array()
        .unwrap()
        .iter()
        .map(candle)
        .collect();
    let mut p = MonthlyFixture {
        rows: rows.clone(),
        verified: true,
    };
    let r = request();
    // A nonexistent root proves this branch needs no candle data/calendar files
    // and never reaches load/save. The provider fixture is its only authority.
    let test_temp = crate::test_temp::TestTempDir::new("wp3-no-store");
    let root = test_temp.path().join("store");
    assert!(!root.exists());
    let response = super::super::read(root.to_str().unwrap(), &r, &mut p)
        .await
        .unwrap();
    assert_eq!(
        response.bars.iter().map(|b| b.candle).collect::<Vec<_>>(),
        expected
    );
    assert_eq!(response.health, Health::Healthy);
    assert!(response.verified && !response.block_new_buy);
    assert!(response
        .bars
        .iter()
        .all(|b| b.state == PeriodState::Closed && b.settlement_at <= r.as_of.timestamp()));
    println!(
        "F14: 2022=[101,116,99,113,780], 2023=[111,126,109,123,780], 2024=[121,136,119,133,780]"
    );
    for case in f["negative_cases"].as_array().unwrap() {
        let mut p = MonthlyFixture {
            rows: rows.clone(),
            verified: true,
        };
        assert_eq!(case["id"], "duplicate_month");
        p.rows.push(rows[0]);
        let r = r.clone();
        let response = super::super::read(root.to_str().unwrap(), &r, &mut p)
            .await
            .unwrap();
        assert!(response.bars.is_empty() && response.block_new_buy && !response.verified);
        let reason = response.reason.unwrap();
        assert!(
            reason.starts_with(case["error"].as_str().unwrap()),
            "{reason}"
        );
        println!("{}: {reason}", case["id"]);
    }
    assert!(!root.exists(), "synthetic Y must not be stored");
    // Monthly source rows retain V0 prices; only the consumed yearly prices
    // exclude them, including the first and last month of the year.
    let zero_months: Vec<_> = rows.iter().take(12).enumerate().map(|(i, c)|
        Candle::new(c.ts, 20.0, 19.0, 21.0, 22.0 + i as f64, 0.0)).collect();
    let mut mixed = zero_months.clone();
    mixed[5] = Candle::new(mixed[5].ts, 30.0, 31.0, 29.0, 30.0, 3.0);
    let year_ts = expected[0].ts;
    assert_eq!(received_years(&mixed).unwrap(),
        vec![Candle::new(year_ts, 30.0, 31.0, 29.0, 30.0, 3.0)]);
    assert_eq!(received_years(&zero_months).unwrap(),
        vec![Candle::new(year_ts, 33.0, 33.0, 33.0, 33.0, 0.0)]);
}

#[tokio::test]
async fn requested_coverage_keeps_received_year_and_reports_actual_shortage() {
    let _guard = lock_owner_tests();
    let rows: Vec<_> = fixture()["months"]
        .as_array()
        .unwrap()
        .iter()
        .take(12)
        .map(candle)
        .collect();
    let mut p = MonthlyFixture {
        rows,
        verified: true,
    };
    let response = read(&request(), &mut p).await.unwrap();
    assert_eq!(response.bars.iter().map(|b| b.candle).collect::<Vec<_>>(), vec![candle(&fixture()["expected"][0])]);
    assert_eq!(response.reason.as_deref(), Some("insufficient_closed_history"));
    assert_eq!(response.health, Health::Gap);
    assert!(response.block_new_buy && response.verified);
    println!("request2022..2024: received2022 values preserved, actual closed1/required3");
}

#[tokio::test]
async fn ls_months_reach_shared_watch_bot_preview_aux_and_benchmark_only_after_close() {
    use crate::graph_runtime::model::{RuntimeGraphNode, RuntimeGraphPlan, RuntimeSeriesRef};
    let _guard = lock_owner_tests();
    let f = fixture();
    let mut months: Vec<_> = f["months"].as_array().unwrap().iter().map(candle).collect();
    // The consumer preserves its ten-year history window. Fill its older years
    // with the same fixture pattern; F14's final three years stay unchanged.
    for year in 2015..2022 {
        for c in months.clone().into_iter().take(12) {
            let month = DateTime::from_timestamp(c.ts, 0).unwrap().month();
            months.push(Candle {
                ts: Utc
                    .with_ymd_and_hms(year, month, 1, 0, 0, 0)
                    .unwrap()
                    .timestamp(),
                ..c
            });
        }
    }
    months.sort_by_key(|c| c.ts);
    let rows: Vec<_> = months.iter().map(|c| json!({
        "date":DateTime::from_timestamp(c.ts,0).unwrap().format("%Y%m%d").to_string(),
        "open":c.open/100.0,"high":c.high/100.0,"low":c.low/100.0,"price":c.close/100.0,"volume":c.volume
    })).collect();
    let app = axum::Router::new().route("/v2/execute", axum::routing::post(move |Json(v): Json<Value>| {
        let rows = rows.clone();
        async move {
            assert_eq!(v["tr"], "t3518");
            assert_eq!(v["body"]["t3518InBlock"]["jgbn"], "2");
            assert_eq!(v["body"]["t3518InBlock"]["symbol"], "SPI@SPX");
            assert_eq!(v["max_physical_attempts"], 1);
            Json(json!({"status":200,"headers":{"tr_cont":"N"},"payload":{
                "rsp_cd":"00000","t3518OutBlock":{"cts_date":""},"t3518OutBlock1":rows},
                "sent_at":"fixture","attempts":1,"result":"success","outcome_unknown":false,"error":null}))
        }
    }));
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let test_temp = crate::test_temp::TestTempDir::new("wp3-consumers");
    let root = test_temp.path().join("store");
    assert!(!root.exists());
    let state = crate::series_fetch::tests::n7f_test_state(&root, "http://127.0.0.1:1");
    let nodes = [
        ("aux", json!({"indicator_id":"sma","params":{"period":2},"series_target":"spx","series_timeframe":"1y"})),
        ("beta", json!({"indicator_id":"beta","params":{"period":2},"benchmark_target":"spx"})),
    ].into_iter().map(|(id, data)| (id.into(), RuntimeGraphNode {
        id:id.into(), kind:"indicator".into(), title:id.into(), data:data.as_object().unwrap().clone()
    })).collect();
    let plan = RuntimeGraphPlan {
        entrypoints: vec![],
        params: Default::default(),
        state_defaults: Default::default(),
        risk: Default::default(),
        position_sizing: None,
        nodes,
        incoming: Default::default(),
        outgoing: Default::default(),
    };
    provider::TEST_COORDINATOR.scope(crate::ls_coordinator::Client::test_fixture(url), async {
        for (instant, last_year) in [("2024-12-31T20:59:59Z", 2023), ("2024-12-31T21:00:00Z", 2024)] {
            let now: DateTime<Utc> = instant.parse().unwrap();
            let available: Vec<_> = months.iter().copied().filter(|c| {
                DateTime::from_timestamp(c.ts,0).unwrap().year() <= last_year
            }).collect();
            let baseline = received_years(&available).unwrap();
            let context = crate::watch_bot::history::context(&state, crate::series_fetch::RuntimeSeriesContextRequest {
                plan:&plan, symbol:"AAPL", base_timeframe:"1y", base_candles:&baseline,
                market_session:Some("regular"), feed_batch:None, now,
                us_daily_signal_timing: Default::default(), base_clocks: None
            }, None, None).await.unwrap();
            assert!(context.benchmark_errors.is_empty(), "{:?}", context.benchmark_errors);
            let aux = &context.series[&RuntimeSeriesRef::new("spx", "1y")];
            assert_eq!(aux, &context.benchmarks["beta"].candles);
            assert_eq!(aux.len(), baseline.len());
            for (actual, expected) in aux.iter().zip(&baseline) {
                assert_eq!(actual.ts, expected.ts);
                for (a, b) in [(actual.open,expected.open),(actual.high,expected.high),(actual.low,expected.low),(actual.close,expected.close),(actual.volume,expected.volume)] {
                    assert!((a-b).abs() < 1e-12);
                }
            }
            println!("shared watch-bot/preview context: {instant} => last year {last_year}, aux == benchmark ({} years)", aux.len());
        }
    }).await;
    server.abort();
    let _ = server.await;
    assert!(!root.join("history-cache").exists());
    // The real preview and watch-bot both use this exact context entrypoint.
    assert!(include_str!("../../main.rs").contains("history::context("));
    assert!(include_str!("../../watch_bot/evaluation.rs").contains("history::context("));
}

#[path = "year_replay.rs"]
mod year_replay;

// The SPX replay fixture logs its settlement alongside the replay cutoff.
fn closed_at(year: i32) -> Result<i64, String> {
    closed_at_for(&request().key, year)
}

// Consume the shared received_cases explicitly; older negative_cases no longer
// include partial/forming/unattributed source as whole-series rejections.
async fn shared_received_case(id: &str) {
    let _guard = lock_owner_tests();
    let f = fixture();
    let case = f["received_cases"].as_array().unwrap().iter()
        .find(|case| case["id"] == id).unwrap();
    let count = case["month_count"].as_u64().unwrap() as usize;
    let mut rows = f["months"].as_array().unwrap().iter().take(count).map(candle).collect::<Vec<_>>();
    let year = case["year"].as_i64().unwrap_or(2022) as i32;
    if year != 2022 {
        for row in &mut rows {
            let d = DateTime::from_timestamp(row.ts, 0).unwrap().date_naive();
            row.ts = NaiveDate::from_ymd_opt(year, d.month(), d.day()).unwrap()
                .and_hms_opt(0, 0, 0).unwrap().and_utc().timestamp();
        }
    }
    struct Received { rows: Vec<Candle>, attributed: bool }
    impl provider::Provider for Received {
        async fn fetch(&mut self, r: &Request, calls: &mut usize) -> Result<provider::Batch, provider::Failure> {
            *calls += 1;
            Ok(provider::Batch {
                bars: self.rows.iter().map(|bar| (bar.ts, *bar)).collect(),
                confirmed_index_months: self.attributed.then(|| (r.key.clone(), self.rows.clone())),
                ..Default::default()
            })
        }
    }
    let mut p = Received { rows, attributed: id != "unverified_source" };
    let mut r = request();
    r.from = NaiveDate::from_ymd_opt(year, 1, 1).unwrap();
    r.to = NaiveDate::from_ymd_opt(year, 12, 31).unwrap();
    r.min_bars = 1;
    if id == "forming_year" { r.as_of = "2026-06-01T16:00:00Z".parse().unwrap(); }
    let response = read(&r, &mut p).await.unwrap();
    let expected = candle(&case["expected"]);
    assert_eq!(response.bars.iter().map(|bar| bar.candle).collect::<Vec<_>>(), vec![expected],
        "shared F14 case={id}, health={:?}, reason={:?}, provider_calls={}", response.health, response.reason, response.provider_calls);
    if id == "unverified_source" { assert_eq!(response.source, case["source"].as_str().unwrap()); }
    if id == "forming_year" {
        assert_eq!(response.bars[0].state, PeriodState::Forming);
        assert_eq!(response.bars[0].settlement_at, "2026-12-31T21:00:00Z".parse::<DateTime<Utc>>().unwrap().timestamp());
        assert!(response.bars[0].current_bar);
    }
}

#[tokio::test]
async fn f14_received_eleven_months_matches_shared_value() { shared_received_case("eleven_months").await; }
#[tokio::test]
async fn f14_received_forming_year_matches_shared_value() { shared_received_case("forming_year").await; }
#[tokio::test]
async fn f14_received_unattributed_months_matches_shared_value() { shared_received_case("unverified_source").await; }

#[test]
fn f14_year_visibility_uses_shared_period_end_clock() {
    let f = fixture();
    let year = candle(&f["expected"][0]);
    assert_eq!(visible_at(year.ts), "2022-12-31T21:00:00Z".parse::<DateTime<Utc>>().unwrap().timestamp());
}

#[test]
fn index_year_boundary_uses_the_market_coordinate() {
    let us = request().key;
    let kr = Key {
        market: "kr".into(),
        axis: "J".into(),
        symbol: "0001".into(),
        timeframe: "Y".into(),
        adjusted: true,
        session: "J".into(),
    };
    kr.validate().unwrap();
    assert!(!kr.consumed_index_year());

    // Already January 1 at 00:30 in Seoul, still December 31 in New York.
    let as_of = "2026-12-31T15:30:00Z".parse::<DateTime<Utc>>().unwrap();
    assert_eq!(local_year_month(as_of, market_zone(&kr)), (2027, 1));
    assert_eq!(local_year_month(as_of, market_zone(&us)), (2026, 12));

    // Core's existing KIS index settlement is 01:00 KST on January 1;
    // the US index settlement is 16:00 ET on December 31.
    let kr_close = "2026-12-31T16:00:00Z".parse::<DateTime<Utc>>().unwrap();
    let us_close = "2026-12-31T21:00:00Z".parse::<DateTime<Utc>>().unwrap();
    assert_eq!(closed_at_for(&kr, 2026).unwrap(), kr_close.timestamp());
    assert_eq!(closed_at_for(&us, 2026).unwrap(), us_close.timestamp());
}

#[test]
fn received_months_quarantine_bad_rows_keep_gaps_and_zero_volume_meaning() {
    let rows = fixture()["months"].as_array().unwrap().iter().take(4).map(candle).collect::<Vec<_>>();
    let mut bad_price = rows[1]; bad_price.close = f64::NAN;
    let bad_time = Candle::new(i64::MAX, 1.0, 1.0, 1.0, 1.0, 1.0);
    let zero = Candle::new(rows[3].ts, 999.0, 1.0, 999.0, 500.0, 0.0);
    assert_eq!(received_years(&[rows[0], bad_price, bad_time, rows[2], zero]).unwrap(),
        vec![Candle::new(rows[0].ts, 101.0, 107.0, 99.0, 104.0, 40.0)]);
    assert!(received_years(&[bad_price, bad_time]).unwrap().is_empty());
    assert!(received_years(&[]).unwrap().is_empty());
    // A missing year does not erase the two actual years.
    let mut later = rows[2]; later.ts = "2024-03-01T00:00:00Z".parse::<DateTime<Utc>>().unwrap().timestamp();
    let years = received_years(&[rows[0], later]).unwrap();
    assert_eq!(years.len(), 2);
    assert_eq!(years[0].close, 102.0);
    assert_eq!(years[1].close, 104.0);
}

#[tokio::test]
async fn actual_empty_fetch_failure_and_partial_failure_preserve_received_facts() {
    let _guard = lock_owner_tests();
    struct Input { rows: Vec<Candle>, failure: bool, transport: bool }
    impl provider::Provider for Input {
        async fn fetch(&mut self, _: &Request, calls: &mut usize) -> Result<provider::Batch, provider::Failure> {
            *calls += 1;
            if self.transport { return Err(provider::Failure { health: Health::QueryFailed, reason: "fixture_query_failed" }); }
            Ok(provider::Batch {
                bars: self.rows.iter().map(|c| (c.ts, *c)).collect(),
                row_received: self.rows.iter().map(|c| (c.ts, "2026-09-04T01:00:00Z".parse().unwrap())).collect(),
                failure: self.failure.then_some(provider::Failure { health: Health::QueryFailed, reason: "fixture_query_failed" }),
                ..Default::default()
            })
        }
    }
    let r = request();
    let empty = read(&r, &mut Input { rows: vec![], failure: false, transport: false }).await.unwrap();
    assert!(empty.bars.is_empty());
    assert_eq!(empty.last_required_closed_ts, None);
    assert_eq!(empty.reason.as_deref(), Some("insufficient_closed_history"));
    let failed = read(&r, &mut Input { rows: vec![], failure: false, transport: true }).await.unwrap();
    assert_eq!(failed.health, Health::QueryFailed);
    assert_eq!(failed.reason.as_deref(), Some("fixture_query_failed"));
    assert!(failed.bars.is_empty() && !failed.verified);
    let row = candle(&fixture()["months"][0]);
    let partial = read(&r, &mut Input { rows: vec![row], failure: true, transport: false }).await.unwrap();
    assert_eq!(partial.bars.iter().map(|b| b.candle).collect::<Vec<_>>(), vec![row]);
    assert_eq!(partial.health, Health::QueryFailed);
    assert_eq!(partial.reason.as_deref(), Some("fixture_query_failed"));
    assert!(!partial.verified);
    assert!(partial.bars.iter().all(|b| b.provider_received), "the bar received before the failure is a real observation");
    assert_eq!(partial.latest_received.as_ref().map(|l| l.ts), partial.bars.last().map(|b| b.candle.ts));
}

/// A year built from fewer months than expected must say so: its slot is Gap
/// (the bar stays visible), while a complete year stays healthy. The request has no
/// evidence of when a series began, so months before the first received month are
/// missing too (a half-year series is not reported as a complete year).
#[tokio::test]
async fn soxx_year_built_from_missing_months_is_reported_partial() {
    let _guard = lock_owner_tests();
    struct SoxxMonths(Vec<Candle>);
    impl provider::Provider for SoxxMonths {
        async fn fetch(
            &mut self,
            r: &Request,
            calls: &mut usize,
        ) -> Result<provider::Batch, provider::Failure> {
            assert_eq!(r.key.timeframe, "M");
            assert_eq!(r.key.symbol, "USI@SOXX");
            assert_eq!(r.key.axis, "USI");
            assert!(r.key.adjusted);
            assert_eq!((r.from.month(), r.from.day()), (1, 1));
            assert_eq!((r.to.month(), r.to.day()), (12, 31));
            *calls += 1;
            Ok(provider::Batch {
                confirmed_index_months: Some((r.key.clone(), std::mem::take(&mut self.0))),
                ..Default::default()
            })
        }
    }
    let month = |y: i32, m: u32| Candle::new(Utc.with_ymd_and_hms(y, m, 1, 0, 0, 0).unwrap().timestamp(), 100.0, 110.0, 90.0, 105.0, 1.0);
    // 2021: only July..December (no start evidence: 6 missing); 2022: complete;
    // 2023: April and May missing; 2024: as_of is June, June missing.
    let mut rows: Vec<_> = (7..=12).map(|m| month(2021, m)).collect();
    rows.extend((1..=12).map(|m| month(2022, m)));
    rows.extend((1..=12).filter(|m| *m != 4 && *m != 5).map(|m| month(2023, m)));
    rows.extend((1..=4).map(|m| month(2024, m)));
    let may = month(2024, 5);
    rows.push(Candle::new(may.ts, 999.0, 999.0, 999.0, 999.0, 0.0));
    let mut r = request();
    r.key.axis = "USI".into();
    r.key.symbol = "USI@SOXX".into();
    r.from = "2021-01-01".parse().unwrap();
    r.as_of = "2024-06-20T12:00:00Z".parse().unwrap();
    let years = super::received_years(&rows, super::local_year_month(r.as_of, chrono_tz::America::New_York)).unwrap();
    assert_eq!(years.iter().map(|(_, missing)| *missing).collect::<Vec<_>>(), vec![6, 0, 2, 1]);
    let mut p = SoxxMonths(rows);
    let root = std::env::temp_dir().join(format!("w11-soxx-no-store-{}", std::process::id()));
    assert!(!root.exists());
    let response = super::super::read(root.to_str().unwrap(), &r, &mut p).await.unwrap();
    assert!(r.key.consumed_index_year());
    assert_eq!(response.provider_calls, 1);
    assert_eq!(response.bars.len(), 4, "received years are never dropped");
    assert_eq!(
        response.continuity.iter().map(|c| c.state).collect::<Vec<_>>(),
        vec![Health::Gap, Health::Healthy, Health::Gap, Health::Gap]
    );
    assert!(response.bars[..3].iter().all(|b| b.state == PeriodState::Closed));
    let current = &response.bars[3];
    assert_eq!(current.state, PeriodState::Forming);
    assert_eq!(current.settlement_at, closed_at_for(&r.key, 2024).unwrap());
    assert_eq!(current.candle, Candle::new(month(2024, 1).ts, 100.0, 110.0, 90.0, 105.0, 4.0));
    assert!(!root.exists(), "synthetic Y must not be stored");
}

/// The current month is the market-local month: 2026-11-01T00:00Z is still
/// October 31 20:00 in New York, so a full January..October series is complete.
#[tokio::test]
async fn expected_months_follow_the_market_local_month_not_utc() {
    let _guard = lock_owner_tests();
    let month = |m: u32| Candle::new(Utc.with_ymd_and_hms(2026, m, 1, 0, 0, 0).unwrap().timestamp(), 100.0, 110.0, 90.0, 105.0, 1.0);
    let rows: Vec<_> = (1..=10).map(month).collect();
    let as_of: DateTime<Utc> = "2026-11-01T00:00:00Z".parse().unwrap();
    let ny = super::received_years(&rows, super::local_year_month(as_of, chrono_tz::America::New_York)).unwrap();
    assert_eq!(ny.iter().map(|(_, m)| *m).collect::<Vec<_>>(), vec![0]);
    // The same function with a zone already in November expects November.
    let seoul = super::received_years(&rows, super::local_year_month(as_of, chrono_tz::Asia::Seoul)).unwrap();
    assert_eq!(seoul.iter().map(|(_, m)| *m).collect::<Vec<_>>(), vec![1]);
}
