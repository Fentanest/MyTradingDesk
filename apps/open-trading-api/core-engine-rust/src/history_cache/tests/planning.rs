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
    use SourceProvider::*;
    let cases = [
        ("kr", "005930", "1m", KisStock1m, "1m", false),
        ("kr", "005930", "5m", KisStock1m, "1m", true),
        ("kr", "005930", "10m", KisStock1m, "1m", true),
        ("kr", "005930", "240m", KisStock1m, "1m", true),
        ("kr", "0001", "1m", KisIndexMinute, "1m", false),
        ("kr", "0001", "5m", KisIndexMinute, "5m", false),
        ("kr", "0001", "3m", KisIndexMinute, "1m", true),
        ("us", "AAPL", "1m", LsOverseasMinute, "1m", false),
        ("us", "AAPL", "5m", LsOverseasMinute, "5m", false),
        ("us", "AAPL", "60m", LsOverseasMinute, "60m", false),
        ("us", "SPI@SPX", "15m", LsOverseasIndex, "15m", false),
        ("us", "SPI@SPX", "Y", LsOverseasIndex, "M", true),
        ("kr", "005930", "D", OfficialPeriod, "D", false),
        ("us", "AAPL", "W", OfficialPeriod, "W", false),
        ("us", "SPI@SPX", "M", OfficialPeriod, "M", false),
        ("kr", "0001", "Y", OfficialPeriod, "Y", false),
    ];
    for (market, symbol, timeframe, provider, source, assemble) in cases {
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
                source_timeframe: source,
                storage_key_timeframe: source,
                protect_key_timeframe: source,
                assemble_in_core: assemble,
            },
            "{market}/{symbol}/{timeframe}"
        );
    }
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
