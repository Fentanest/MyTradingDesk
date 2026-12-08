use super::*;

/// Frozen legacy-chart wall clock: 2026-12-01 10:00 ET (EST), regular session.
const FIXED_NOW: &str = "2026-12-01T15:00:00Z";
/// Frozen daily-chart wall clock: 2026-12-01 17:00 ET (after session).
const FIXED_DAILY_NOW: &str = "2026-12-01T22:00:00Z";

fn epoch(at: &str) -> i64 {
    chrono::DateTime::parse_from_rfc3339(at)
        .unwrap()
        .timestamp()
}

fn golden_path(name: &str) -> std::path::PathBuf {
    std::path::Path::new(env!("CARGO_MANIFEST_DIR"))
        .join("src/ls_overseas_chart/tests/golden")
        .join(format!("{name}.json"))
}

/// Only fields that still read the live wall clock are normalized, and only when
/// they carry a value. A `null` stays `null` so null↔value changes are caught
/// (`L7-K2-PLAN.md` §4-5-2).
fn normalize(value: &mut Value) {
    match value {
        Value::Object(map) => {
            for (key, child) in map.iter_mut() {
                match key.as_str() {
                    "observed_at" | "evaluated_at" if !child.is_null() => {
                        *child = json!("<normalized>")
                    }
                    _ => normalize(child),
                }
            }
        }
        Value::Array(items) => items.iter_mut().for_each(normalize),
        _ => {}
    }
}

fn check(name: &str, body: Value) {
    let mut body = body;
    normalize(&mut body);
    let actual = serde_json::to_string_pretty(&body).unwrap();
    let expected = std::fs::read_to_string(golden_path(name))
        .unwrap_or_else(|e| panic!("missing golden {name}: {e}"));
    assert_eq!(actual, expected, "golden {name} changed");
}

fn candle(date: &str, time: &str, open: f64, close: f64, volume: f64) -> OverseasCandle {
    let ts = us_session::local_yyyymmdd_hhmmss_to_epoch(date, time);
    let state = us_session::at(ts);
    OverseasCandle {
        ts,
        local_date: date.to_string(),
        local_time: time.to_string(),
        trading_date: state.trading_date,
        session: Some(state.code),
        open,
        high: open.max(close) + 1.0,
        low: open.min(close) - 1.0,
        close,
        volume,
        amount: volume * close,
    }
}

/// A fixed legacy minute observation with premarket, regular, after and
/// previous-evening daytime rows. Injected through `MinuteChartInput::Received`,
/// so the provider is never contacted.
fn minute_fetch() -> OverseasChartFetch {
    OverseasChartFetch {
        request_generation: 7,
        first_page_requested_at: Some(epoch(FIXED_NOW) - 2),
        completed_at: Some(epoch(FIXED_NOW) - 1),
        requested_start_date: "20260801".into(),
        parse_errors: 0,
        tr: "g3203".into(),
        gubun: String::new(),
        candles: vec![
            candle("20261130", "203000", 100.0, 101.0, 10.0),
            candle("20261130", "210000", 101.0, 102.0, 11.0),
            candle("20261201", "080000", 102.0, 103.0, 12.0),
            candle("20261201", "090000", 103.0, 104.0, 13.0),
            candle("20261201", "093000", 104.0, 105.0, 14.0),
            candle("20261201", "100000", 105.0, 106.0, 15.0),
            candle("20261201", "103000", 106.0, 107.0, 16.0),
            candle("20261201", "110000", 107.0, 108.0, 17.0),
            candle("20261201", "163000", 108.0, 109.0, 18.0),
            candle("20261201", "170000", 109.0, 110.0, 19.0),
        ],
        market_open_local: "093000".into(),
        market_close_local: "160000".into(),
        timediff: "-14".into(),
        pages: 1,
        truncated: false,
        failure_reason: None,
        end_signal: None,
        reached_floor: false,
        genuine_empty: false,
    }
}

fn minute_body_for(
    symbol: &str,
    fetch: OverseasChartFetch,
    ncnt: u32,
    session_filter: Option<&'static str>,
) -> Value {
    let now = epoch(FIXED_NOW);
    let state = Arc::new(EngineState::default());
    let runtime = tokio::runtime::Builder::new_current_thread()
        .enable_all()
        .build()
        .unwrap();
    let result = runtime
        .block_on(build_chart_at(
            now,
            &state,
            None,
            symbol,
            "82",
            "1m",
            Some(ncnt),
            "20261201",
            None,
            true,
            std::time::Duration::from_secs(1),
            Some(MinuteChartInput::Received(Box::new(fetch))),
        ))
        .unwrap();
    render_at(
        now,
        symbol,
        "82",
        "1m",
        Some(ncnt),
        session_filter,
        5000,
        &result,
        false,
        None,
    )
}

fn minute_body(ncnt: u32, session_filter: Option<&'static str>) -> Value {
    minute_body_for("GOLDEN", minute_fetch(), ncnt, session_filter)
}

#[test]
fn legacy_minute_wire_is_byte_identical() {
    for ncnt in [1u32, 3, 5, 60, 240] {
        check(
            &format!("minute_{ncnt}m_all"),
            minute_body(ncnt, None),
        );
        check(
            &format!("minute_{ncnt}m_regular"),
            minute_body(ncnt, Some(us_session::REGULAR)),
        );
    }
}

#[test]
fn daytime_minute_wire_is_byte_identical() {
    check(
        "minute_daytime",
        minute_body(1, Some(us_session::DAYTIME)),
    );
}

#[test]
fn normalized_regular_minute_wire_is_byte_identical() {
    // K2-5: the route retires the regular/pre/after minute mode. Daytime and
    // daily tokens keep their current filter.
    assert_eq!(
        normalize_chart_session(Some(1), Some(us_session::REGULAR)),
        None
    );
    assert_eq!(
        normalize_chart_session(Some(1), Some(us_session::PREMARKET)),
        None
    );
    assert_eq!(
        normalize_chart_session(Some(1), Some(us_session::AFTER)),
        None
    );
    assert_eq!(
        normalize_chart_session(Some(1), Some(us_session::DAYTIME)),
        Some(us_session::DAYTIME)
    );
    assert_eq!(
        normalize_chart_session(None, Some(us_session::REGULAR)),
        Some(us_session::REGULAR)
    );
    check(
        "minute_1m_regular_normalized",
        minute_body(
            1,
            normalize_chart_session(Some(1), Some(us_session::REGULAR)),
        ),
    );
}

#[test]
fn empty_minute_wire_is_byte_identical() {
    // An empty response keeps `persistence_coverage.observed_at` as null; the
    // normalizer must not turn that null into a sentinel.
    let mut fetch = minute_fetch();
    fetch.candles.clear();
    let body = minute_body_for("GOLDEN", fetch, 1, None);
    assert_eq!(body["count"], 0);
    assert!(body["persistence_coverage"]["observed_at"].is_null());
    check("minute_empty", body);
}

/// Index candles carry no session label and their daily `ts` is UTC midnight.
fn index_daily_result(period: &'static str) -> ChartResult {
    let dates: &[&str] = match period {
        "D" => &["20261127", "20261126", "20261125"],
        "W" => &["20261128", "20261121", "20261114"],
        "M" => &["20261128", "20261031", "20260930"],
        _ => &["20251231", "20241231", "20231231"],
    };
    let candles: Vec<OverseasCandle> = dates
        .iter()
        .enumerate()
        .map(|(i, date)| {
            let ts = chrono::NaiveDate::parse_from_str(date, "%Y%m%d")
                .unwrap()
                .and_hms_opt(0, 0, 0)
                .unwrap()
                .and_utc()
                .timestamp();
            let base = 2000.0 + i as f64;
            OverseasCandle {
                ts,
                local_date: date.to_string(),
                local_time: String::new(),
                trading_date: format!("{}-{}-{}", &date[0..4], &date[4..6], &date[6..8]),
                session: None,
                open: base,
                high: base + 5.0,
                low: base - 5.0,
                close: base + 2.0,
                volume: 0.0,
                amount: 0.0,
            }
        })
        .collect();
    let now = epoch(FIXED_DAILY_NOW);
    let mut prov = Provenance {
        source: "ls_t3518".into(),
        include_today: false,
        live_leg_rows: candles.len(),
        live_leg_outcome: "bars".into(),
        ..Default::default()
    };
    finalize_current_bar_authority(&mut prov, &candles, "SPI@SPX", period, None, now);
    ChartResult {
        fetch: OverseasChartFetch {
            tr: "t3518".into(),
            gubun: period.into(),
            candles,
            market_open_local: "093000".into(),
            market_close_local: "160000".into(),
            timediff: "-14".into(),
            pages: 1,
            ..Default::default()
        },
        prov,
    }
}

fn index_minute_result() -> ChartResult {
    let now = epoch(FIXED_NOW);
    let state = Arc::new(EngineState::default());
    let fetch = OverseasChartFetch {
        tr: "t3518".into(),
        candles: vec![
            candle("20261201", "093000", 2000.0, 2001.0, 0.0),
            candle("20261201", "100000", 2001.0, 2002.0, 0.0),
            candle("20261201", "110000", 2002.0, 2003.0, 0.0),
            candle("20261201", "163000", 2003.0, 2004.0, 0.0),
        ],
        market_open_local: "093000".into(),
        market_close_local: "160000".into(),
        timediff: "-14".into(),
        pages: 1,
        ..Default::default()
    };
    let runtime = tokio::runtime::Builder::new_current_thread()
        .enable_all()
        .build()
        .unwrap();
    runtime
        .block_on(build_chart_at(
            now,
            &state,
            None,
            "SPI@SPX",
            "82",
            "1m",
            Some(5),
            "20261201",
            None,
            true,
            std::time::Duration::from_secs(1),
            Some(MinuteChartInput::Received(Box::new(fetch))),
        ))
        .unwrap()
}

#[test]
fn index_minute_and_daily_wire_is_byte_identical() {
    let now = epoch(FIXED_NOW);
    let minute = index_minute_result();
    check(
        "index_minute_5m",
        render_at(now, "SPI@SPX", "82", "1m", Some(5), None, 5000, &minute, false, None),
    );
    let daily_now = epoch(FIXED_DAILY_NOW);
    for period in ["D", "W", "M", "Y"] {
        let result = index_daily_result(period);
        check(
            &format!("index_daily_{period}"),
            render_at(daily_now, "SPI@SPX", "82", period, None, None, 5000, &result, false, None),
        );
    }
}

#[tokio::test]
async fn desk_chart_projection_wire_is_byte_identical() {
    let now = epoch(FIXED_NOW);
    let test_temp = crate::test_temp::TestTempDir::new("l7-k2-golden-desk");
    let state = Arc::new(EngineState {
        data_root: test_temp.path().to_string_lossy().into(),
        ..Default::default()
    });
    for (period, ncnt) in [("1m", 1u32), ("5m", 5)] {
        let result = build_chart_at(
            now,
            &state,
            None,
            "GOLDEN",
            "82",
            "1m",
            Some(ncnt),
            "20261201",
            Some(1),
            true,
            std::time::Duration::from_secs(1),
            Some(MinuteChartInput::Received(Box::new(minute_fetch()))),
        )
        .await
        .unwrap();
        let body = render_at(
            now, "GOLDEN", "82", "1m", Some(ncnt), None, 5000, &result, false, None,
        );
        let request = DeskChartRequest {
            exchange: "NAS".into(),
            period: period.into(),
            days: Some(1),
            to: Some("20261201".into()),
            limit: 5000,
            include_today: true,
        };
        let as_of = chrono::DateTime::<chrono::Utc>::from_timestamp(now, 0).unwrap();
        let body = with_desk_chart_clocked(
            as_of,
            body,
            &state,
            "GOLDEN",
            Some(&request),
            false,
            &result.prov,
        )
        .await;
        for field in [
            "rows",
            "observed_rows",
            "windows",
            "range",
            "confirmed_session_counts",
            "unconfirmed_count",
            "dispatch",
        ] {
            assert!(
                body["desk_chart"].get(field).is_some(),
                "{period}: desk_chart.{field} missing"
            );
        }
        check(&format!("desk_{period}"), body);
    }
}

/// g3204 rows for each period. Daily charts need a provider (the observation
/// path fails with `ls=None`), so this uses the same fixture coordinator that
/// `period_rootcause` uses.
fn daily_rows(period: &str) -> Vec<Value> {
    let dates: &[&str] = match period {
        "D" => &["20261127", "20261126", "20261125", "20261124"],
        "W" => &["20261128", "20261121", "20261114"],
        "M" => &["20261128", "20261031", "20260930"],
        _ => &["20251231", "20241231", "20231231"],
    };
    dates
        .iter()
        .enumerate()
        .map(|(i, date)| {
            let base = 100.0 + i as f64;
            json!({"date": date, "open": base, "high": base + 2.0, "low": base - 2.0,
                "close": base + 1.0, "volume": 1000 + i, "amount": 2000 + i})
        })
        .collect()
}

fn daily_engine(root: &std::path::Path, url: &str) -> Arc<EngineState> {
    Arc::new(EngineState {
        candles: crate::candle::CandleStore::new(),
        fundamentals: crate::fundamentals::FundamentalsStore::new(),
        http: reqwest::Client::new(),
        auth: None,
        ls_auth: Some(crate::ls_rest::LsAuth::test_fixture_at(url)),
        data_root: root.to_string_lossy().into(),
        gateway_internal_url: "http://127.0.0.1:1".into(),
        context_service_url: "http://127.0.0.1:1".into(),
        realtime_hub: crate::ws::RealtimeHub::new(),
        watch_bot: crate::watch_bot::WatchBotManager::default(),
    })
}

async fn daily_server(period: &'static str) -> (String, tokio::task::JoinHandle<()>) {
    let app = axum::Router::new().route(
        "/v2/execute",
        axum::routing::post(move |_: Json<Value>| async move {
            Json(json!({
                "status": 200,
                "headers": {"tr_cont": "N"},
                "attempts": 1,
                "result": "success",
                "outcome_unknown": false,
                "payload": {
                    "rsp_cd": "00000",
                    "g3204OutBlock": {"cts_date": "", "s_time": "093000", "e_time": "160000", "timediff": "-14"},
                    "g3204OutBlock1": daily_rows(period)
                }
            }))
        }),
    );
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let url = format!("http://{}", listener.local_addr().unwrap());
    let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    (url, server)
}

#[tokio::test]
async fn daily_wire_is_byte_identical() {
    for period in ["D", "W", "M", "Y"] {
        let (url, server) = daily_server(period).await;
        let test_temp = crate::test_temp::TestTempDir::new("l7-k2-golden-daily");
        let state = daily_engine(test_temp.path(), &url);
        let now = epoch(FIXED_DAILY_NOW);
        let result = build_chart_at(
            now,
            &state,
            state.ls_auth.as_ref(),
            "GOLDEN",
            "82",
            period,
            None,
            "20261201",
            None,
            false,
            std::time::Duration::from_secs(5),
            None,
        )
        .await
        .unwrap();
        let body = render_at(now, "GOLDEN", "82", period, None, None, 5000, &result, false, None);
        check(&format!("daily_{period}"), body);
        server.abort();
        let _ = server.await;
    }
}

#[test]
fn market_hours_note_is_byte_identical() {
    // ET 18:00 LS supply stop note (CM-06 §2-2), including an early close.
    let note = market_hours_note("093000", "160000");
    let early = market_hours_note("093000", "130000");
    check(
        "market_hours_note",
        json!({"regular": note, "early_close": early}),
    );
}
