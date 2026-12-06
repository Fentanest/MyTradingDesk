use super::*;
use crate::ls_rest::{EndSignal, OverseasCandle};
use provider::{Batch, BrokerProvider, Failure, Provider};

fn request() -> Request {
    Request {
        key: Key {
            market: "us".into(),
            axis: "NAS".into(),
            symbol: "AAPL".into(),
            timeframe: "1m".into(),
            adjusted: false,
            session: "all".into(),
        },
        from: "2026-10-01".parse().unwrap(),
        to: "2026-10-02".parse().unwrap(),
        as_of: "2026-10-02T13:35:00Z".parse().unwrap(),
        min_bars: 1,
    }
}

#[test]
fn source_spec_resolves_storage_and_protection_to_the_real_source() {
    use SourceLane::*;
    use SourceProvider::*;
    let cases = [
        ("kr", "005930", "1m", KisStock1m, Kis, "1m", false, false),
        ("kr", "005930", "3m", KisStock1m, Kis, "1m", true, false),
        ("kr", "005930", "5m", KisStock1m, Kis, "1m", true, false),
        ("kr", "005930", "10m", KisStock1m, Kis, "1m", true, false),
        ("kr", "005930", "240m", KisStock1m, Kis, "1m", true, false),
        ("kr", "0001", "1m", KisIndexMinute, Kis, "1m", false, false),
        ("kr", "0001", "5m", KisIndexMinute, Kis, "5m", false, false),
        ("kr", "0001", "10m", KisIndexMinute, Kis, "10m", false, true),
        ("kr", "0001", "60m", KisIndexMinute, Kis, "60m", false, true),
        ("kr", "0001", "3m", KisIndexMinute, Kis, "1m", true, false),
        ("kr", "0001", "15m", KisIndexMinute, Kis, "1m", true, false),
        ("kr", "0001", "30m", KisIndexMinute, Kis, "1m", true, false),
        ("kr", "0001", "120m", KisIndexMinute, Kis, "1m", true, false),
        ("kr", "0001", "240m", KisIndexMinute, Kis, "1m", true, false),
        ("us", "AAPL", "1m", LsOverseasMinute, Ls, "1m", false, false),
        ("us", "AAPL", "5m", LsOverseasMinute, Ls, "5m", false, true),
        ("us", "AAPL", "60m", LsOverseasMinute, Ls, "60m", false, true),
        ("us", "SPI@SPX", "1m", LsOverseasIndex, Ls, "1m", false, false),
        ("us", "SPI@SPX", "5m", LsOverseasIndex, Ls, "5m", false, true),
        ("us", "SPI@SPX", "15m", LsOverseasIndex, Ls, "15m", false, true),
        ("us", "SPI@SPX", "60m", LsOverseasIndex, Ls, "60m", false, true),
        ("us", "SPI@SPX", "Y", LsOverseasIndex, Ls, "M", true, false),
        ("kr", "005930", "D", KisOfficialPeriod, Kis, "D", false, false),
        ("us", "AAPL", "W", LsOfficialPeriod, Ls, "W", false, false),
        ("us", "SPI@SPX", "M", LsOfficialPeriod, Ls, "M", false, false),
        ("kr", "0001", "Y", KisOfficialPeriod, Kis, "Y", false, false),
    ];
    for (market, symbol, timeframe, provider, lane, source, assemble, direct_v2) in cases {
        let key = Key {
            market: market.into(),
            symbol: symbol.into(),
            timeframe: timeframe.into(),
            ..request().key
        };
        assert_eq!(
            resolve_source_spec(&key),
            SourceSpec {
                provider,
                lane,
                source_timeframe: source,
                storage_key_timeframe: source,
                protect_key_timeframe: source,
                assemble_in_core: assemble,
            },
            "{market}/{symbol}/{timeframe}"
        );
        assert_eq!(uses_direct_v2(&key), direct_v2, "{key:?}");
    }
}

#[tokio::test]
async fn lane_dispatch_rejects_unlisted_and_keeps_kr_off_the_ls_tail() {
    use axum::{routing::post, Router};
    use serde_json::json;
    use std::sync::{Arc, Mutex};

    let hits = Arc::new(Mutex::new(0usize));
    let seen = hits.clone();
    let app = Router::new().route(
        "/v2/execute",
        post(move || {
            let seen = seen.clone();
            async move {
                *seen.lock().unwrap() += 1;
                Json(json!({
                    "status": 500,
                    "headers": {},
                    "attempts": 1,
                    "result": "throttle",
                    "outcome_unknown": false,
                    "payload": {"rsp_cd": "IGW00201", "rsp_msg": "호출 거래건수를 초과하였습니다"}
                }))
            }
        }),
    );
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let mut provider = BrokerProvider {
        http: reqwest::Client::new(),
        gateway: "http://127.0.0.1:1".into(),
        coordinator: Some(crate::ls_coordinator::Client::test_fixture(url)),
        deadline: None,
    };

    // A KR key is a KIS source even when it reaches the tail path: the LS lane
    // must not be contacted.
    let mut kr = request();
    kr.key.market = "kr".into();
    kr.key.axis = "J".into();
    kr.key.symbol = "005930".into();
    kr.key.timeframe = "1m".into();
    kr.key.session = "J".into();
    kr.key.adjusted = false;
    let mut calls = 0;
    let _ = provider.fetch_tail(&kr, &mut calls, 0).await;
    assert_eq!(*hits.lock().unwrap(), 0, "KR key must never hit the LS tail lane");

    // The same path for a US key still uses the LS lane.
    let us = request();
    let mut calls = 0;
    let _ = provider.fetch_tail(&us, &mut calls, 0).await;
    assert_eq!(*hits.lock().unwrap(), 1, "US key must use the LS tail lane");

    // A coordinate with no table row is rejected before any lane call.
    let mut unknown = request();
    unknown.key.market = "jp".into();
    unknown.key.symbol = "7203".into();
    let mut calls = 0;
    let rejected = match provider.fetch(&unknown, &mut calls).await {
        Err(failure) => failure,
        Ok(_) => panic!("unlisted source coordinate must be rejected"),
    };
    assert_eq!(rejected.reason, "unsupported_source_coordinate");
    assert_eq!(*hits.lock().unwrap(), 1, "an unlisted key must not reach LS");
    server.abort();
}

#[test]
fn lane_separates_kis_and_ls_period_sources() {
    use SourceLane::*;
    let key = |market: &str, symbol: &str, timeframe: &str| Key {
        market: market.into(),
        symbol: symbol.into(),
        timeframe: timeframe.into(),
        ..request().key
    };
    // Domestic daily is the KIS lane; overseas daily is the LS lane.
    assert_eq!(resolve_source_spec(&key("kr", "005930", "D")).lane, Kis);
    assert_eq!(resolve_source_spec(&key("us", "AAPL", "D")).lane, Ls);
    for timeframe in ["D", "W", "M", "Y"] {
        assert_eq!(resolve_source_spec(&key("kr", "0001", timeframe)).lane, Kis);
        assert_eq!(resolve_source_spec(&key("us", "SPI@SPX", timeframe)).lane, Ls);
    }
    // US stock minutes can never take the KIS lane.
    for timeframe in ["1m", "3m", "5m", "10m", "15m", "30m", "60m", "120m", "240m"] {
        let us = key("us", "AAPL", timeframe);
        let spec = resolve_source_spec(&us);
        assert_eq!(spec.lane, Ls, "{timeframe}");
        assert_ne!(spec.provider, SourceProvider::KisStock1m, "{timeframe}");
    }
    // An unlisted market is rejected instead of defaulting to a lane.
    let unknown_key = key("jp", "7203", "1m");
    let unknown = resolve_source_spec(&unknown_key);
    assert_eq!(unknown.lane, Unsupported);
    assert_eq!(unknown.provider, SourceProvider::Unsupported);
}

struct Root(std::path::PathBuf);

impl Root {
    fn new() -> Self {
        let path =
            std::env::temp_dir().join(format!("w5-c1-{}", window_observation::nonce().unwrap()));
        std::fs::create_dir(&path).unwrap();
        Self(path)
    }

    fn path(&self) -> &str {
        self.0.to_str().unwrap()
    }
}

impl Drop for Root {
    fn drop(&mut self) {
        std::fs::remove_dir_all(&self.0).unwrap();
    }
}

async fn loopback(app: axum::Router) -> (BrokerProvider, tokio::task::JoinHandle<()>) {
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let gateway = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let provider = BrokerProvider {
        http: provider::PAGE_HTTP.clone(),
        coordinator: Some(crate::ls_coordinator::Client::test_fixture(gateway.clone())),
        gateway,
        deadline: None,
    };
    (provider, server)
}

fn epoch(utc: &str) -> i64 {
    utc.parse::<DateTime<Utc>>().unwrap().timestamp()
}

#[tokio::test]
async fn kis_index_minutes_preserve_native_rows_and_isolate_legacy_cache() {
    use axum::{extract::Query, response::IntoResponse, routing::get, Router};
    use serde_json::json;
    use std::sync::Mutex;

    for (requested, sent_period, time, offset, unavailable) in [
        ("10m", "10m", "091000", 600, false),
        ("60m", "60m", "100000", 3600, false),
        ("3m", "1m", "090100", 0, false),
        ("3m", "1m", "090100", 0, true),
    ] {
        let root = Root::new();
        let mut r = request();
        r.key = Key {
            market: "kr".into(),
            axis: "J".into(),
            symbol: "0001".into(),
            timeframe: requested.into(),
            adjusted: true,
            session: "J".into(),
        };
        r.from = r.to;
        let start = epoch("2026-10-02T00:00:00Z");
        let dir = root.0.join("history-cache");
        let legacy = dir.join(format!("{}.json", r.key.file_id().unwrap()));
        let native = requested != "3m";
        let prior = json!({"key": r.key, "bars": [Candle::new(start, 1., 2., 1., 2., 99.)]});
        if native {
            std::fs::create_dir(&dir).unwrap();
            std::fs::write(&legacy, prior.to_string()).unwrap();
            assert!(load(&legacy, &r.key).unwrap().is_none());
        }

        let seen = Arc::new(Mutex::new(Vec::new()));
        let calls = seen.clone();
        let app = Router::new().route(
            "/internal/candle-ingestion/history-cache/0001",
            get(move |Query(q): Query<BTreeMap<String, String>>| {
                calls.lock().unwrap().push(q["period"].clone());
                async move {
                    if unavailable {
                        return StatusCode::SERVICE_UNAVAILABLE.into_response();
                    }
                    // Native zero-volume OHLC would be flattened by reassembly.
                    let first = json!({"stck_bsop_date":"20261002", "stck_cntg_hour":time,
                        "bstp_nmix_oprc":100, "bstp_nmix_hgpr":105, "bstp_nmix_lwpr":98,
                        "bstp_nmix_prpr":103, "cntg_vol":0});
                    let mut rows = vec![first];
                    if !native {
                        rows.insert(
                            0,
                            json!({"stck_bsop_date":"20261002", "stck_cntg_hour":"090200",
                            "bstp_nmix_oprc":110, "bstp_nmix_hgpr":115, "bstp_nmix_lwpr":109,
                            "bstp_nmix_prpr":114, "cntg_vol":7}),
                        );
                    }
                    Json(json!({"rt_cd":"0", "output2":rows})).into_response()
                }
            }),
        );
        let (mut p, server) = loopback(app).await;
        let response = read(root.path(), &r, &mut p).await.unwrap();
        assert_eq!(response.provider_calls, 1, "{requested}");
        assert_eq!(*seen.lock().unwrap(), [sent_period]);
        if unavailable {
            assert_eq!(response.health, Health::QueryFailed);
            assert_eq!(response.reason.as_deref(), Some("provider_query_failed"));
            assert!(!response.verified && response.bars.is_empty());
        } else {
            let expected = if native {
                Candle::new(start + offset, 100., 105., 98., 103., 0.)
            } else {
                Candle::new(start, 110., 115., 109., 114., 7.)
            };
            assert!(response.verified, "{requested}: {:?}", response.reason);
            assert_eq!(
                response.bars.iter().map(|b| b.candle).collect::<Vec<_>>(),
                [expected]
            );
            if native {
                assert_eq!(
                    std::fs::read(&legacy).unwrap(),
                    prior.to_string().as_bytes()
                );
                let stored = segments::load_v2(root.path(), &r.key, None, None)
                    .unwrap()
                    .unwrap();
                assert_eq!(stored.saved.bars, [expected]);
            }
        }
        server.abort();
        let _ = server.await;
    }
}

#[tokio::test]
async fn t3518_index_15m_uses_native_period_and_distinguishes_page_endings() {
    use axum::{body::Body, response::IntoResponse, routing::post, Router};
    use serde_json::{json, Value};
    use std::sync::Mutex;

    for (case, expected_health, expected_reason, page_count) in [
        ("terminal", Health::Healthy, None, 1),
        ("empty", Health::Healthy, None, 2),
        (
            "repeat",
            Health::Unverified,
            Some("provider_response_invalid"),
            2,
        ),
        (
            "transport",
            Health::QueryFailed,
            Some("provider_query_failed"),
            2,
        ),
        ("year", Health::Healthy, None, 1),
    ] {
        let root = Root::new();
        let year = case == "year";
        let mut r = request();
        r.key = Key {
            axis: "SPI".into(),
            symbol: "SPI@SPX".into(),
            timeframe: if year { "Y" } else { "15m" }.into(),
            adjusted: true,
            session: "regular".into(),
            ..r.key
        };
        r.as_of = if year {
            "2027-01-02T00:00:00Z"
        } else {
            "2026-10-02T14:15:00Z"
        }
        .parse()
        .unwrap();
        let captured = Arc::new(Mutex::new(Vec::new()));
        let seen = captured.clone();
        let app = Router::new().route("/v2/execute", post(move |Json(input): Json<Value>| {
            let mut seen = seen.lock().unwrap();
            let page = seen.len();
            seen.push(input);
            async move {
                if case == "transport" && page == 1 {
                    let broken = Err::<String, _>(std::io::Error::other("fixture disconnect"));
                    return Body::from_stream(futures::stream::iter([broken])).into_response();
                }
                let rows = if case == "empty" && page == 1 {
                    vec![]
                } else {
                    vec![json!({"date":"20261002", "time":"094500", "open":1, "high":2,
                        "low":0.5, "price":1.5, "volume":if year { 17 } else { 0 }})]
                };
                Json(json!({
                    "status":200, "headers":{"tr_cont":if year || case == "terminal" { "N" } else { "Y" },
                        "tr_cont_key":"next"},
                    "payload":{"rsp_cd":"00000", "t3518OutBlock":{"cts_date":"20261002",
                        "cts_time":"094500"}, "t3518OutBlock1":rows},
                    "attempts":1, "result":"success", "outcome_unknown":false, "error":null
                })).into_response()
            }
        }));
        let (mut p, server) = loopback(app).await;
        let response = read(root.path(), &r, &mut p).await.unwrap();
        assert_eq!(response.provider_calls, page_count, "{case}");
        {
            let inputs = captured.lock().unwrap();
            assert_eq!(inputs.len(), page_count, "{case}");
            for (page, input) in inputs.iter().enumerate() {
                assert_eq!(input["tr"], "t3518");
                assert_eq!(input["continuation"], page != 0);
                assert_eq!(
                    input["continuation_key"].as_str(),
                    (page != 0).then_some("next")
                );
                assert_eq!(
                    input["body"]["t3518InBlock"],
                    json!({
                        "kind":"S", "symbol":"SPI@SPX", "cnt":500,
                        "jgbn": if year { "2" } else { "3" }, "nmin": if year { 0 } else { 15 },
                        "cts_date":if page == 0 { "" } else { "20261002" },
                        "cts_time":if page == 0 { "" } else { "094500" }
                    }),
                    "{case} page {page}"
                );
            }
        }
        assert_eq!(
            response.health, expected_health,
            "{case}: {:?}",
            response.reason
        );
        assert_eq!(response.reason.as_deref(), expected_reason, "{case}");
        assert_eq!(response.verified, expected_reason.is_none(), "{case}");
        let expected = if year {
            assert_eq!(response.continuity[0].state, Health::Gap);
            assert!(!root
                .0
                .join("history-cache")
                .join(format!("{}.json", r.key.file_id().unwrap()))
                .exists());
            Candle::new(epoch("2026-01-01T00:00:00Z"), 100., 200., 50., 150., 17.)
        } else {
            Candle::new(epoch("2026-10-02T13:45:00Z"), 100., 200., 50., 150., 0.)
        };
        assert_eq!(
            response.bars.iter().map(|b| b.candle).collect::<Vec<_>>(),
            [expected],
            "{case}"
        );
        server.abort();
        let _ = server.await;
    }
}

#[test]
fn kr_stock_three_minute_assembly_matches_desk_intraday_fixture() {
    // Keep these received rows and expected buckets in sync with kr-intraday-cache.test.ts.
    let start = epoch("2026-10-02T00:00:00Z");
    let input = [
        Candle::new(start, 80., 150., 50., 75., 0.),
        Candle::new(start + 120, 100., 106., 98., 104., 7.),
        Candle::new(start + 180, 104., 110., 103., 109., 5.),
        Candle::new(start + 240, 109., 113., 101., 107., 3.),
        Candle::new(start + 360, 107., 120., 90., 108., 0.),
    ];
    assert_eq!(
        crate::candle_time::aggregate_minute_bars(&input, 3),
        [
            Candle::new(start, 100., 106., 98., 104., 7.),
            Candle::new(start + 180, 104., 113., 101., 107., 8.),
            Candle::new(start + 360, 108., 108., 108., 108., 0.),
        ]
    );
}

fn source_batch(r: &Request) -> Batch {
    let candles: Vec<_> = [
        ("2026-10-01T13:30:00Z", "20261001", "093000"),
        ("2026-10-02T13:30:00Z", "20261002", "093000"),
        ("2026-10-02T13:31:00Z", "20261002", "093100"),
    ]
    .into_iter()
    .map(|(ts, day, time)| OverseasCandle {
        ts: ts.parse::<DateTime<Utc>>().unwrap().timestamp(),
        local_date: day.into(),
        local_time: time.into(),
        trading_date: format!("{}-{}-{}", &day[..4], &day[4..6], &day[6..]),
        session: Some("regular"),
        open: 100.0,
        high: 102.0,
        low: 99.0,
        close: 101.0,
        volume: 10.0,
        amount: 1010.0,
    })
    .collect();
    Batch {
        received_at: Some(r.as_of + chrono::Duration::seconds(8)),
        row_received: candles
            .iter()
            .enumerate()
            .map(|(i, c)| (c.ts, r.as_of + chrono::Duration::seconds(8 + i as i64)))
            .collect(),
        bars: candles
            .iter()
            .map(|c| {
                (
                    c.ts,
                    Candle::new(c.ts, c.open, c.high, c.low, c.close, c.volume),
                )
            })
            .collect(),
        observation: Some(OverseasChartFetch {
            request_generation: 12,
            first_page_requested_at: Some(r.as_of.timestamp() + 1),
            completed_at: Some(r.as_of.timestamp() + 10),
            requested_start_date: "20260930".into(),
            tr: "g3203".into(),
            candles,
            pages: 2,
            end_signal: Some(EndSignal::TrContN),
            ..Default::default()
        }),
        ..Default::default()
    }
}

fn seed(root: &Root, r: &Request, batch: &Batch, complete: bool) {
    segments::write_received(
        root.path(),
        r,
        batch,
        Some(segments::Coverage {
            from: r.from,
            to: r.to,
            as_of: r.as_of,
            complete,
        }),
    )
    .unwrap();
}

#[derive(Default)]
struct CountingProvider {
    full: usize,
    tail: usize,
}

impl Provider for CountingProvider {
    async fn fetch(
        &mut self,
        _: &Request,
        calls: &mut usize,
    ) -> std::result::Result<Batch, Failure> {
        self.full += 1;
        *calls += 1;
        Err(Failure::query())
    }

    async fn fetch_tail(
        &mut self,
        _: &Request,
        calls: &mut usize,
        _: i64,
    ) -> std::result::Result<Batch, Failure> {
        self.tail += 1;
        *calls += 1;
        Err(Failure::query())
    }
}

#[tokio::test]
async fn same_boundary_reuses_original_observation_and_row_receipts_with_zero_calls() {
    let root = Root::new();
    let r = request();
    let original = source_batch(&r);
    seed(&root, &r, &original, true);
    let identity = segments::observation_id(root.path(), &r.key).unwrap();
    let mut p = CountingProvider::default();
    let out = read_with_intent(root.path(), &r, &mut p, false, false)
        .await
        .unwrap();
    assert_eq!((out.provider_calls, p.full, p.tail), (0, 0, 0));
    assert!(out.verified && out.block_new_buy);
    assert_eq!(out.cache_observed_at, original.received_at);
    assert_eq!(
        out.bars
            .iter()
            .map(|b| (b.candle, b.bar_observed_at))
            .collect::<Vec<_>>(),
        original
            .bars
            .values()
            .map(|c| (*c, Some(original.row_received[&c.ts])))
            .collect::<Vec<_>>()
    );
    assert_eq!(
        serde_json::to_value(out.observation).unwrap(),
        serde_json::to_value(original.observation).unwrap()
    );
    assert_eq!(
        segments::observation_id(root.path(), &r.key).unwrap(),
        identity
    );
}

#[tokio::test]
async fn missing_or_unconfirmed_evidence_and_explicit_validation_always_call_source() {
    for case in [
        "corrupt",
        "incomplete",
        "no_observation",
        "parse_errors",
        "periodic",
        "reconnect",
        "advanced",
        "coverage_clock",
    ] {
        let root = Root::new();
        let mut r = request();
        let mut original = source_batch(&r);
        if case == "no_observation" {
            original.observation = None;
        } else if case == "parse_errors" {
            original.observation.as_mut().unwrap().parse_errors = 1;
        } else if case == "coverage_clock" {
            // Completion happened at the first request's instant. The later
            // request (+1s) arrived after it, so it must recheck the source.
            original.observation.as_mut().unwrap().completed_at =
                Some(r.as_of.timestamp());
        }
        seed(&root, &r, &original, case != "incomplete");
        if case == "corrupt" {
            let dir = root
                .0
                .join("history-cache/segments-v1")
                .join(r.key.file_id().unwrap());
            let names = std::fs::read_dir(dir).unwrap().map(|e| e.unwrap().path());
            let old = names
                .filter(|p| {
                    p.file_name()
                        .unwrap()
                        .to_str()
                        .unwrap()
                        .starts_with("20261001-")
                })
                .next()
                .unwrap();
            std::fs::write(old, b"broken part").unwrap();
        }
        if case == "advanced" {
            r.as_of += chrono::Duration::minutes(1);
        } else if case == "coverage_clock" {
            r.as_of += chrono::Duration::seconds(1);
        }
        let mut p = CountingProvider::default();
        let out = crate::us_chart_lane::VALIDATION
            .scope(
                case == "reconnect",
                read_with_intent(root.path(), &r, &mut p, false, case == "periodic"),
            )
            .await
            .unwrap();
        assert_eq!((out.provider_calls, p.full + p.tail), (1, 1), "{case}");
        assert!(!out.verified, "{case}");
    }
}

#[tokio::test]
async fn disk_prior_connects_one_physical_tail_page_and_leaves_longer_gaps_unfinished() {
    use axum::{routing::post, Router};
    use serde_json::{json, Value};
    use std::sync::atomic::{AtomicUsize, Ordering};

    for overlap in [true, false] {
        let root = Root::new();
        let mut r = request();
        let original = source_batch(&r);
        // Direct disk seed only: no successful acquisition in this process.
        seed(&root, &r, &original, true);
        r.as_of += chrono::Duration::minutes(1);
        let sent = Arc::new(AtomicUsize::new(0));
        let physical = sent.clone();
        let app = Router::new().route("/v2/execute", post(move |Json(body): Json<Value>| {
            let call = physical.fetch_add(1, Ordering::SeqCst);
            async move {
                assert_eq!(body["body"]["g3203InBlock"]["ncnt"], 1);
                assert_eq!(body["body"]["g3203InBlock"]["cts_time"], "");
                assert_eq!(call, 0);
                let times = if overlap { vec!["093300", "093200", "093100"] } else { vec!["093300"] };
                Json(json!({
                    "status": 200, "headers":{"tr_cont":"Y","tr_cont_key":"next"},
                    "payload":{"rsp_cd":"00000",
                        "g3203OutBlock":{"cts_date":"20261002","cts_time":"093000"},
                        "g3203OutBlock1":times.into_iter().map(|time| json!({
                            "date":"20261002","loctime":time,"open":100,"high":102,"low":99,"close":101,"exevol":10
                        })).collect::<Vec<_>>()
                    },
                    "attempts":1,"result":"success","outcome_unknown":false,"error":null
                }))
            }
        }));
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let gateway = format!("http://{}", listener.local_addr().unwrap());
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
        let mut p = BrokerProvider {
            http: provider::PAGE_HTTP.clone(),
            coordinator: Some(crate::ls_coordinator::Client::test_fixture(gateway.clone())),
            gateway,
            deadline: None,
        };
        let out = read_with_intent(root.path(), &r, &mut p, false, true)
            .await
            .unwrap();
        assert_eq!((out.provider_calls, sent.load(Ordering::SeqCst)), (1, 1));
        let check = out.observation_check.unwrap();
        assert_eq!(out.verified, overlap);
        assert_eq!(check.state, if overlap { "applied" } else { "error" });
        assert_eq!(check.boundary_advanced, overlap);
        assert_eq!(out.bars.len(), 4);
        let first = out.bars.first().unwrap();
        assert_eq!(
            first.bar_observed_at,
            original.row_received.get(&first.candle.ts).copied()
        );
        assert_eq!(
            out.observation.unwrap().candles.len(),
            if overlap { 4 } else { 3 }
        );
        assert_eq!(
            out.reason.as_deref(),
            if overlap {
                None
            } else {
                Some("history_call_budget_exhausted")
            }
        );
        let stored = segments::load_window(root.path(), &r.key, r.from, r.to, false)
            .unwrap()
            .unwrap();
        assert_eq!(stored.saved.pending_before.is_none(), overlap);
        server.abort();
    }
}
