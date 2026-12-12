//! WTS #125 piece 2: US chronological (`"all"`, pre/regular/after) minute input for the watch
//! bot — order freshness guard, realtime merge, request coordinates, protection keys.
use super::*;
use crate::candle_expectations::CalendarState;
use chrono::{DateTime, NaiveDate, Utc};

fn et(date: &str, hour: u32, minute: u32, second: u32) -> i64 {
    let day = NaiveDate::parse_from_str(date, "%Y-%m-%d").unwrap();
    crate::us_session::local_naive_to_epoch(day.and_hms_opt(hour, minute, second).unwrap())
}

fn at(ts: i64) -> DateTime<Utc> {
    DateTime::from_timestamp(ts, 0).unwrap()
}

fn bar(ts: i64) -> Candle {
    Candle::new(ts, 100.0, 101.0, 99.0, 100.0, 10.0)
}

/// Calendar + one-symbol US catalog. `open` days are ordinary sessions, `closed` days known holidays.
fn fixture(name: &str, open: &[&str], closed: &[&str]) -> crate::test_temp::TestTempDir {
    let dir = crate::test_temp::TestTempDir::new(name);
    let day = |d: &str| NaiveDate::parse_from_str(d, "%Y-%m-%d").unwrap();
    let mut entries: Vec<_> = open
        .iter()
        .map(|d| crate::candle_expectations::tests::ordinary("us", "regular", day(d)))
        .collect();
    entries.extend(closed.iter().map(|d| {
        crate::candle_expectations::tests::entry("us", "regular", day(d), CalendarState::ConfirmedClosed)
    }));
    crate::wts_calendar::write_fixture(dir.path(), entries);
    let master = crate::us_master::catalog_path(dir.path().to_str().unwrap());
    std::fs::create_dir_all(master.parent().unwrap()).unwrap();
    std::fs::write(
        master,
        serde_json::to_vec(&serde_json::json!({
            "synced_at":"2026-12-01T00:00:00Z", "sources":[],
            "counts":{"total":1,"eligible":1,"excluded":0,"by_exchange":{},"by_security_type":{},"by_exclude_reason":{},"eligible_by_exchcd":{}},
            "symbols":[{"symbol":"AAPL","raw_symbol":"AAPL","exchange":"NAS","exchange_id":"22",
                "exchange_name":"NASDAQ","name_ko":"fixture","name_en":"fixture","security_type":"2",
                "currency":"USD","industry_code":"","tick_size_type":"","classification":"",
                "exchcd":"82","eligible":true}]
        }))
        .unwrap(),
    )
    .unwrap();
    dir
}

fn guard(root: &std::path::Path, session: &str, timeframe: &str, candles: &[Candle], now: i64) -> Result<(), String> {
    Inputs::primary(timeframe, candles, Ok(())).check(root.to_str().unwrap(), "AAPL", session, at(now))
}

const NOV: [&str; 3] = ["2026-11-10", "2026-11-11", "2026-11-12"];

/// R1 + U1: ET 20:00~04:00 and closed instants never authorize a new judgment, for every
/// selected US session, on weekdays, Friday night, Sunday night and the DST Sundays.
#[test]
fn r1_daytime_and_closed_instants_authorize_nothing() {
    let dir = fixture("w125-r1", &NOV, &[]);
    let instants = [
        ("Thu 21:00", et("2026-11-12", 21, 0, 0)),
        ("Fri 03:50", et("2026-11-13", 3, 50, 0)),
        ("Fri 21:00 (closed)", et("2026-11-13", 21, 0, 0)),
        ("Sun 21:00", et("2026-11-15", 21, 0, 0)),
        ("DST-end Sun 21:00", et("2026-11-01", 21, 0, 0)),
        ("DST-start Sun 21:00", et("2026-03-08", 21, 0, 0)),
    ];
    for session in ["premarket", "regular", "after", "daytime"] {
        for (name, now) in instants {
            let error = guard(dir.path(), session, "5m", &[bar(now - 600)], now).unwrap_err();
            assert!(error.contains("주간거래 시간 · 시간순 분봉 입력 없음"), "{session} {name}: {error}");
        }
    }
    // The same candles authorize a regular-session decision at its own time.
    let candles = [bar(et("2026-11-12", 15, 0, 0))];
    guard(dir.path(), "regular", "5m", &candles, et("2026-11-12", 15, 5, 30)).unwrap();
}

/// B4 + N-d: the freshness requirement is the union of the three sessions, so a `regular`
/// strategy at 08:50 ET needs the premarket tail; a stale or missing tail blocks it.
#[test]
fn b4_regular_strategy_needs_the_premarket_tail_before_the_open() {
    let dir = fixture("w125-b4", &NOV, &[]);
    let now = et("2026-11-12", 8, 50, 30);
    for session in ["premarket", "regular", "after"] {
        guard(dir.path(), session, "5m", &[bar(et("2026-11-12", 8, 45, 0))], now).unwrap();
        for stale in [et("2026-11-12", 8, 30, 0), et("2026-11-11", 19, 55, 0)] {
            let error = guard(dir.path(), session, "5m", &[bar(stale)], now).unwrap_err();
            assert!(error.contains("봉 신선도 미확인"), "{session}: {error}");
        }
    }
    // Calendar state of any session unavailable -> unverified, not a pass.
    let dir = fixture("w125-b4-unavailable", &["2026-11-10", "2026-11-11"], &[]);
    let error = guard(dir.path(), "regular", "5m", &[bar(et("2026-11-12", 8, 45, 0))], now).unwrap_err();
    assert!(error.contains("봉 신선도 미확인"), "{error}");
}

/// U2: a US holiday 10:00 ET has no slot; the guard walks back to the previous trading day's
/// last settled bar, while the entry itself is blocked by the official calendar.
#[test]
fn u2_holiday_walks_back_and_the_calendar_blocks_entry() {
    let dir = fixture("w125-u2", &NOV, &["2026-11-13"]);
    let now = et("2026-11-13", 10, 0, 30);
    guard(dir.path(), "regular", "5m", &[bar(et("2026-11-12", 19, 55, 0))], now).unwrap();
    assert!(guard(dir.path(), "regular", "5m", &[bar(et("2026-11-12", 15, 55, 0))], now).is_err());
    let context = crate::session_evaluation::SessionEvaluationContext::live(
        dir.path().to_str().unwrap(), "regular", now, now, None,
    )
    .unwrap();
    assert_eq!(context.entry_allowed().unwrap_err(), "calendar_known_closed");
}

/// N-d: DST transition weeks (fall back 2026-11-01, spring forward 2026-03-08).
#[test]
fn n_d_dst_transition_mornings_keep_the_same_union_rule() {
    let dir = fixture("w125-dst", &["2026-11-02", "2026-03-09"], &[]);
    for date in ["2026-11-02", "2026-03-09"] {
        let now = et(date, 8, 50, 30);
        guard(dir.path(), "regular", "5m", &[bar(et(date, 8, 45, 0))], now).unwrap();
        assert!(guard(dir.path(), "regular", "5m", &[bar(et(date, 7, 45, 0))], now).is_err(), "{date}");
    }
}

/// N7: WTS's own 120m/240m native buckets straddle the 09:30 open; in EST and EDT their
/// chronological end and the order guard agree.
#[test]
fn n7_native_120m_and_240m_boundary_bars_pass_in_est_and_edt() {
    let dir = fixture("w125-n7", &["2026-01-15", "2026-07-16"], &[]);
    for date in ["2026-01-15", "2026-07-16"] {
        for (timeframe, minutes, start_hour, now_hour) in [("120m", 120, 8, 10), ("240m", 240, 8, 12)] {
            let start = et(date, start_hour, 0, 0);
            assert_eq!(
                crate::us_minute::chronological_minute_end(start, minutes),
                et(date, now_hour, 0, 0),
                "{date} {timeframe}"
            );
            assert!(crate::us_minute::is_us_chronological_minute_bar(start, minutes), "{date} {timeframe}");
            let now = et(date, now_hour, 0, 30);
            guard(dir.path(), "regular", timeframe, &[bar(start)], now).unwrap();
            let stale = [bar(et(date, start_hour - 4, 0, 0))];
            assert!(guard(dir.path(), "regular", timeframe, &stale, now).is_err(), "{date} {timeframe}");
        }
    }
}

// ---- R4: realtime merge on the chronological line ------------------------------------------

fn feed(minutes: &[Candle], observed: DateTime<Utc>, session: &str) -> series::CheckedCandleBatchSeries {
    series::CheckedCandleBatchSeries {
        bars: minutes.to_vec(),
        source: None,
        session: Some(session.into()),
        capture_coverage: None,
        finality: None,
        observed_at: None,
        newest_ts: None,
        writer_failure_windows: vec![],
        writer_receipts: minutes
            .iter()
            .map(|bar| series::WriterReceiptBarState {
                ts: bar.ts,
                owner_id: None,
                flush_seq: None,
                origin: None,
                sink: crate::n16_writer_receipt_adapter::EvidenceSink {
                    provider: "fixture".into(),
                    market: "us".into(),
                    listing_exchange: "NAS".into(),
                    symbol: "AAPL".into(),
                    feed_axis: session.into(),
                    tr: String::new(),
                    channel: "trade".into(),
                },
                state: None,
                source: None,
                session: Some(session.into()),
                capture_coverage: None,
                finality: None,
                observed_at: Some(observed.to_rfc3339()),
                collection_generation: None,
            })
            .collect(),
    }
}

#[test]
fn r4_boundary_bucket_is_formed_only_from_a_stored_prefix() {
    let start = et("2026-01-15", 9, 30, 0);
    let bucket = et("2026-01-15", 9, 0, 0);
    let minutes: Vec<Candle> = (0..20)
        .map(|i| {
            let (high, low) = (104.0 + i as f64, 102.0 + i as f64);
            Candle::new(start + i * 60, 103.0 + i as f64, if i == 5 { 120.0 } else { high }, if i == 7 { 90.0 } else { low }, 103.0 + i as f64, 10.0)
        })
        .collect();
    let now = et("2026-01-15", 9, 50, 30);
    let observed = at(now - 10);
    let feed = feed(&minutes, observed, "regular");
    let earlier = Candle::new(et("2026-01-15", 8, 0, 0), 99.0, 100.0, 98.0, 99.5, 500.0);

    // No stored prefix row: the regular minutes alone must not fabricate a 09:00 bucket.
    let mut clocks: RowClocks = [(earlier.ts, 1)].into();
    let out = merge_observed_minutes(vec![earlier], &mut clocks, &minutes, "60m", &feed, "regular", now).unwrap();
    assert_eq!(out, vec![earlier]);
    assert_eq!(clocks, [(earlier.ts, 1)].into());
    assert!(require_primary_forming(true, &out, out.len()).is_err());

    // Stored forming prefix: open kept, extremes widened, close = latest minute, volume only
    // counts whole minutes after the prefix's own receipt, receipt = the feed's.
    let prefix = Candle::new(bucket, 100.0, 105.0, 99.0, 101.0, 1000.0);
    let prefix_clock = et("2026-01-15", 9, 35, 20) * 1000;
    let mut clocks: RowClocks = [(earlier.ts, 1), (bucket, prefix_clock)].into();
    let out = merge_observed_minutes(vec![earlier, prefix], &mut clocks, &minutes, "60m", &feed, "regular", now).unwrap();
    // minutes at/after 09:36 (14 of the 20) add volume.
    assert_eq!(out, vec![earlier, Candle::new(bucket, 100.0, 123.0, 90.0, 122.0, 1000.0 + 14.0 * 10.0)]);
    assert_eq!(clocks[&bucket], observed.timestamp_millis());

    // A prefix without its own receipt cannot be extended: left untouched.
    let mut clocks: RowClocks = [(earlier.ts, 1)].into();
    let out = merge_observed_minutes(vec![earlier, prefix], &mut clocks, &minutes, "60m", &feed, "regular", now).unwrap();
    assert_eq!(out, vec![earlier, prefix]);

    // A settled bucket (end <= now) is never overwritten.
    let settled_now = et("2026-01-15", 10, 1, 0);
    let mut clocks: RowClocks = [(bucket, prefix_clock)].into();
    let out = merge_observed_minutes(vec![prefix], &mut clocks, &minutes, "60m", &feed, "regular", settled_now).unwrap();
    assert_eq!(out, vec![prefix]);
}

#[test]
fn r4_daytime_realtime_minutes_are_not_merged() {
    let start = et("2026-01-15", 20, 30, 0);
    let minutes: Vec<Candle> = (0..5).map(|i| bar(start + i * 60)).collect();
    let now = start + 5 * 60 + 5;
    let feed = feed(&minutes, at(now - 3), "daytime");
    let stored = vec![bar(et("2026-01-15", 19, 55, 0))];
    let mut clocks: RowClocks = [(stored[0].ts, 7)].into();
    let out = merge_observed_minutes(stored.clone(), &mut clocks, &minutes, "5m", &feed, "daytime", now).unwrap();
    assert_eq!(out, stored);
    assert_eq!(clocks, [(stored[0].ts, 7)].into());
}

#[test]
fn r4_domestic_merge_is_the_unchanged_store_and_live_merge() {
    let kst_open = "2026-01-15T00:00:00Z".parse::<DateTime<Utc>>().unwrap().timestamp(); // 09:00 KST
    let minutes: Vec<Candle> = (0..4).map(|i| Candle::new(kst_open + i * 60, 100.0, 101.0 + i as f64, 99.0, 100.5, 10.0)).collect();
    let now = kst_open + 4 * 60 + 5;
    let feed = feed(&minutes, at(now - 2), "J");
    let session = crate::candle_expectations::MarketSession::parse("J").unwrap();
    let mut adopted = Vec::new();
    let expected = crate::merge_store_and_live_minute(Vec::new(), &minutes, 5, session, now, |ts, _| adopted.push(ts));
    let mut clocks = RowClocks::new();
    let out = merge_observed_minutes(Vec::new(), &mut clocks, &minutes, "5m", &feed, "J", now).unwrap();
    assert_eq!(out, expected);
    assert_eq!(clocks.keys().copied().collect::<Vec<_>>(), adopted);
}

// ---- B2 / R5 / R2 / N-f: request coordinates ------------------------------------------------

fn all_key(timeframe: &str) -> Key {
    Key { market: "us".into(), axis: "NAS".into(), symbol: "AAPL".into(), adjusted: false, timeframe: timeframe.into(), session: "all".into() }
}

#[test]
fn r5_request_start_sizes_the_all_line_from_the_bar_need_only() {
    let to = NaiveDate::from_ymd_opt(2026, 11, 12).unwrap();
    let days = |key: &Key, bars| (to - request_start(key, to, bars)).num_days();
    assert_eq!(days(&all_key("1m"), 200), 14);
    assert_eq!(days(&all_key("5m"), 5000), 66);
    assert_eq!(days(&all_key("120m"), 200), 64);
    assert_eq!(days(&all_key("1m"), 1_000_000), 400);
    // Everything else keeps its previous span.
    let regular = Key { session: "regular".into(), ..all_key("5m") };
    assert_eq!(days(&regular, 200), 400);
    assert_eq!(days(&Key { timeframe: "D".into(), session: "regular".into(), ..all_key("5m") }, 200), 400);
    let kr = Key { market: "kr".into(), axis: "J".into(), symbol: "005930".into(), adjusted: false, timeframe: "5m".into(), session: "J".into() };
    assert_eq!(days(&kr, 5000), 40);
}

fn state(root: &std::path::Path) -> crate::state::EngineState {
    crate::state::EngineState { data_root: root.to_str().unwrap().into(), ..Default::default() }
}

#[test]
fn b2_input_request_reads_the_all_line_and_repair_request_keeps_the_selected_session() {
    let dir = fixture("w125-b2", &NOV, &[]);
    let state = state(dir.path());
    // Thu 21:00 ET: the US trading date has already rolled to Friday.
    let now = at(et("2026-11-12", 21, 0, 0));
    let input = watch_input_request(&state, "AAPL", "self", "5m", "regular", now, 100).unwrap();
    assert!(input.key.all_sessions());
    assert_eq!(input.to, NaiveDate::from_ymd_opt(2026, 11, 13).unwrap());
    assert_eq!((input.to - input.from).num_days(), 14);
    let repair = watch_repair_request(&state, "AAPL", "regular", now).unwrap();
    assert_eq!((repair.key.timeframe.as_str(), repair.key.session.as_str()), ("1m", "regular"));
    assert!(!repair.key.all_sessions());
    assert_eq!(repair.to, NaiveDate::from_ymd_opt(2026, 11, 12).unwrap());
    // Daily bars and the index are not US chronological minute inputs.
    let daily = watch_input_request(&state, "AAPL", "self", "1d", "regular", now, 50).unwrap();
    assert_eq!((daily.key.timeframe.as_str(), daily.key.session.as_str()), ("D", "regular"));
}

#[test]
fn r2_the_warmed_shortcut_never_serves_the_all_line() {
    assert!(!warmed_shortcut_allowed(&all_key("5m")));
    assert!(warmed_shortcut_allowed(&Key { session: "regular".into(), ..all_key("1m") }));
    let kr = Key { market: "kr".into(), axis: "J".into(), symbol: "005930".into(), adjusted: false, timeframe: "1m".into(), session: "J".into() };
    assert!(warmed_shortcut_allowed(&kr));
}

/// R2 end to end: with a warm, complete-looking `"all"` file and a readiness proof, the shortcut
/// would return the stale rows without any provider call; the chronological line must instead
/// read the provider and come back with the newest bar.
#[tokio::test]
async fn r2_the_all_line_with_readiness_reads_the_provider_not_the_warmed_file() {
    use crate::history_cache::test_ls::{et_epoch, model, serve, TEST_COORDINATOR};
    let _owner = crate::history_cache::lock_owner_tests();
    let day = NaiveDate::from_ymd_opt(2026, 11, 12).unwrap();
    let mut open = Vec::new();
    let mut d = NaiveDate::from_ymd_opt(2026, 10, 19).unwrap();
    while d <= day {
        if chrono::Datelike::weekday(&d).num_days_from_monday() < 5 {
            open.push(d.format("%Y-%m-%d").to_string());
        }
        d = d.succ_opt().unwrap();
    }
    let open_refs: Vec<&str> = open.iter().map(String::as_str).collect();
    let dir = fixture("w125-r2", &open_refs, &[]);
    let state = state(dir.path());
    let now = et_epoch(day, 11, 0) + 30;
    let model = model(day - chrono::Duration::days(25), day, now, 60);
    let (base, server) = serve(model.clone()).await;
    let client = crate::ls_coordinator::Client::test_fixture(base);
    let _clock = crate::test_chart_clock::Enabled::freeze(now, "AAPL");
    let readiness = MinuteReadiness { no_trade: None };
    let read = |when: i64| {
        let state = &state;
        let client = client.clone();
        async move {
            TEST_COORDINATOR
                .scope(client, async move {
                    fetch_for_minute_input(
                        state, "AAPL", "self", "1m", "regular", at(when),
                        MinuteInput { minimum_bars: 100, deadline: None, readiness: Some(readiness) },
                    )
                    .await
                })
                .await
        }
    };
    let cold = read(now).await.unwrap();
    assert!(entry_health(&cold).is_ok(), "cold read is healthy: {:?}", cold.reason);
    model.hits.store(0, std::sync::atomic::Ordering::SeqCst);

    // Ten minutes later the stored file is complete-looking but stale.
    let later = now + 600;
    model.now.store(later, std::sync::atomic::Ordering::SeqCst);
    let request = watch_input_request(&state, "AAPL", "self", "1m", "regular", at(later), 100).unwrap();
    assert!(request.key.all_sessions());
    let warmed = crate::history_cache::warmed_watch_minute_history(dir.path().to_str().unwrap(), &request)
        .expect("the warmed file exists and is complete-looking");
    assert!(entry_health(&warmed).is_ok(), "the shortcut would have accepted the stale file");
    let newest = later.div_euclid(60) * 60;
    assert!(warmed.bars.iter().all(|b| b.candle.ts < newest), "and it lacks the current minute");

    let _clock = crate::test_chart_clock::Enabled::freeze(later, "AAPL");
    let response = read(later).await.unwrap();
    assert!(model.hits.load(std::sync::atomic::Ordering::SeqCst) >= 1, "the provider was read");
    assert!(response.bars.iter().any(|b| b.candle.ts == newest), "the current minute arrived");
    server.abort();
}

fn job_config(session: &str, timeframe: &str, code: &str, exchange: &str) -> WatchBotJobConfig {
    let mut config: WatchBotJobConfig = serde_json::from_value(serde_json::json!({
        "id": "w125", "name": "w125", "strategy_name": "s", "dry_run": true,
        "execution_provider": "kis", "execution_profile": "prod"
    }))
    .unwrap();
    config.market_session = Some(session.into());
    config.signal_timeframe = timeframe.into();
    config.stocks = serde_json::from_value(serde_json::json!([{"code": code, "exchange": exchange}])).unwrap();
    config
}

/// N-f: protection pins the indicator-input line and, outside `daytime`, the selected-session
/// `1m` repair key — exactly the keys the evaluation reads.
#[test]
fn n_f_job_protection_keys_match_what_the_evaluation_reads() {
    let dir = fixture("w125-nf", &NOV, &[]);
    let state = state(dir.path());
    let root = dir.path().to_str().unwrap();
    let keys = |session, timeframe, code, exchange| {
        let mut keys = job_protection_keys(&state, &job_config(session, timeframe, code, exchange));
        keys.sort_by(|a, b| a.timeframe.cmp(&b.timeframe));
        keys
    };
    for session in ["premarket", "regular", "after"] {
        assert_eq!(
            keys(session, "5m", "AAPL", "NAS"),
            vec![
                order_coordinate(root, "AAPL", "self", "1m", session).unwrap(),
                input_coordinate(root, "AAPL", "self", "5m", session).unwrap(),
            ],
            "{session}"
        );
    }
    // daytime: only the input line; no `1m` repair key (the evaluation never runs it).
    assert_eq!(keys("daytime", "5m", "AAPL", "NAS"), vec![input_coordinate(root, "AAPL", "self", "5m", "daytime").unwrap()]);
    // Daily bars and KR minutes keep the previous coordinates.
    assert_eq!(keys("regular", "1d", "AAPL", "NAS"), vec![order_coordinate(root, "AAPL", "self", "1d", "regular").unwrap()]);
    let kr = keys("J", "5m", "005930", "KRX");
    assert_eq!(kr.len(), 2);
    assert!(kr.iter().all(|key| key.market == "kr" && key.session == "J"));
}

// ---- B8 / N5: annualisation and regime cadence ---------------------------------------------

#[test]
fn b8_chronological_minutes_annualise_over_960_minutes_a_day() {
    let closes = [100.0, 101.0, 100.5, 102.0, 101.0, 103.0, 102.0, 104.0, 103.0, 105.0];
    let candles: Vec<Candle> = closes.iter().enumerate().map(|(i, c)| Candle::new(i as i64 * 300, *c, *c, *c, *c, 1.0)).collect();
    let run = |timeframe, chronological| {
        super::portfolio_risk::volatility_target_quantity(&candles, 1000, timeframe, 20.0, 5, 10.0, chronological).unwrap()
    };
    let (regular, chronological) = (run("5m", false), run("5m", true));
    let ratio = chronological.realised_annual_pct / regular.realised_annual_pct;
    assert!((ratio - (192.0_f64 / 78.0).sqrt()).abs() < 1e-9, "{ratio}");
    assert!(chronological.quantity < regular.quantity);
    // Daily bars ignore the flag; 10m/120m/240m are supported.
    assert_eq!(run("1d", true).realised_annual_pct, run("1d", false).realised_annual_pct);
    for timeframe in ["10m", "120m", "240m"] {
        assert!(run(timeframe, false).realised_annual_pct.is_finite(), "{timeframe}");
        assert!(run(timeframe, true).realised_annual_pct > run(timeframe, false).realised_annual_pct, "{timeframe}");
    }
}

#[test]
fn n5_regime_cadence_knows_10m_120m_and_240m() {
    let policy = WatchBotRiskPolicy {
        regime_source: Some("supercycle_score".into()),
        regime_update_every_bars: Some(2),
        regime_bull_on_score: Some(1.0),
        regime_bull_off_score: Some(0.5),
        regime_bull_weight: Some(1.0),
        regime_bear_weight: Some(0.5),
        ..WatchBotRiskPolicy::default()
    };
    for (timeframe, seconds) in [("10m", 600), ("120m", 7_200), ("240m", 14_400)] {
        let mut row = WatchBotStockRuntime { current_regime_score: Some(1.2), ..WatchBotStockRuntime::default() };
        assert_eq!(super::regime_policy::regime_quantity(&mut row, &policy, timeframe, 10_000, 8).unwrap().0, 8, "{timeframe}");
        row.current_regime_score = Some(0.0);
        // One bar later the cadence (2 bars) still holds the bull decision; two bars later it flips.
        assert_eq!(super::regime_policy::regime_quantity(&mut row, &policy, timeframe, 10_000 + seconds, 8).unwrap().0, 8, "{timeframe}");
        assert_eq!(super::regime_policy::regime_quantity(&mut row, &policy, timeframe, 10_000 + 2 * seconds, 8).unwrap().0, 4, "{timeframe}");
    }
}
