//! WTS #125 piece 3 (D528): a `daytime` strategy reads the chronological `"all_with_daytime"`
//! line (weekly-daytime + pre/regular/after, 1,440 minutes a trading date). The staleness rule
//! is unchanged: a missing or stale daytime bar blocks every new decision (fail-closed).
use super::w125_p2_tests::{at, bar, et, feed, fixture, guard, job_config, state, NOV};
use super::*;
use chrono::NaiveDate;

/// Trading dates around the Sunday 2026-11-15 20:00 ET weekly open.
const WEEK: [&str; 7] = [
    "2026-11-10", "2026-11-11", "2026-11-12", "2026-11-13", "2026-11-16", "2026-11-17", "2026-11-18",
];

fn daytime_key(timeframe: &str) -> Key {
    Key {
        market: "us".into(), axis: "NAS".into(), symbol: "AAPL".into(), adjusted: false,
        timeframe: timeframe.into(), session: "all_with_daytime".into(),
    }
}

/// D528 ①: fresh daytime bars authorize a decision at Sunday 20:00, Monday 21:00 and Tuesday
/// 03:50 ET (the midnight wrap is inside the line).
#[test]
fn d528_fresh_daytime_bars_pass_the_guard_through_the_weekly_open_and_the_midnight_wrap() {
    let dir = fixture("w125-p3-fresh", &WEEK, &[]);
    for (name, now, last_bar) in [
        ("Sun 20:05 (weekly open)", et("2026-11-15", 20, 5, 30), et("2026-11-15", 20, 0, 0)),
        ("Mon 21:00", et("2026-11-16", 21, 0, 30), et("2026-11-16", 20, 55, 0)),
        ("Mon 23:55 wrap", et("2026-11-17", 0, 0, 30), et("2026-11-16", 23, 55, 0)),
        ("Tue 03:50", et("2026-11-17", 3, 50, 30), et("2026-11-17", 3, 45, 0)),
    ] {
        guard(dir.path(), "daytime", "5m", &[bar(last_bar)], now).unwrap_or_else(|e| panic!("{name}: {e}"));
    }
    // The freshness horizon is the next settled daytime slot, not the end of the day.
    let valid_until = Inputs::primary("5m", &[bar(et("2026-11-16", 20, 55, 0))], Ok(()))
        .valid_until(dir.path().to_str().unwrap(), "AAPL", "daytime", at(et("2026-11-16", 21, 0, 30)))
        .unwrap();
    assert_eq!(valid_until, et("2026-11-16", 21, 5, 0));
}

/// D528 ②~④ (the staleness rule is unchanged): at 21:00 ET with only the 19:55 bar, or a bar
/// older than the newest settled 20:55 slot, nothing is authorized; Friday night is closed; a
/// non-daytime strategy at the same instant still gets the `Expired` block.
#[test]
fn d528_a_missing_or_stale_daytime_bar_and_closed_hours_block_every_new_decision() {
    let dir = fixture("w125-p3-stale", &WEEK, &[]);
    let now = et("2026-11-16", 21, 0, 30);
    for (name, last_bar) in [
        ("only the 19:55 after-hours bar", et("2026-11-16", 19, 55, 0)),
        ("20:50, one slot behind 20:55", et("2026-11-16", 20, 50, 0)),
        ("Monday premarket", et("2026-11-16", 8, 0, 0)),
    ] {
        let error = guard(dir.path(), "daytime", "5m", &[bar(last_bar)], now).unwrap_err();
        assert!(error.contains("봉 신선도 미확인") || error.contains("필요한 최근 완성봉"), "{name}: {error}");
    }
    // A fresh bar followed by an unreadable instant: a stale bar at 04:00 Tuesday premarket start.
    assert!(guard(dir.path(), "daytime", "5m", &[bar(et("2026-11-17", 3, 0, 0))], et("2026-11-17", 3, 50, 30)).is_err());
    // Friday 21:00 ET is closed (Friday 20:00 ET to Sunday 20:00 ET).
    for closed in [et("2026-11-13", 21, 0, 30), et("2026-11-14", 12, 0, 0), et("2026-11-15", 19, 59, 30)] {
        let error = guard(dir.path(), "daytime", "5m", &[bar(et("2026-11-13", 19, 55, 0))], closed).unwrap_err();
        assert!(error.contains("미국장 휴장 시간"), "{closed}: {error}");
    }
    // The non-daytime line keeps the unchanged 21:00 ET `Expired` block, even with a daytime bar.
    for session in ["premarket", "regular", "after"] {
        let error = guard(dir.path(), session, "5m", &[bar(et("2026-11-16", 20, 55, 0))], now).unwrap_err();
        assert!(error.contains("주간거래 시간 · 시간순 분봉 입력 없음"), "{session}: {error}");
    }
}

/// N-r5-1: Sunday 21:00 ET before a Monday US holiday. The four sessions of the Monday trading
/// date are known closed, so the guard walks back to the previous trading day's last settled
/// bar (sells are decided on it), while the official calendar blocks every buy.
#[test]
fn n_r5_1_holiday_eve_sunday_walks_back_and_the_calendar_blocks_buys() {
    // The official calendar lists the weekend and the Monday holiday as closed dates.
    let dir = fixture(
        "w125-p3-holiday",
        &["2026-11-10", "2026-11-11", "2026-11-12", "2026-11-13", "2026-11-17"],
        &["2026-11-14", "2026-11-15", "2026-11-16"],
    );
    let now = et("2026-11-15", 21, 0, 30);
    guard(dir.path(), "daytime", "5m", &[bar(et("2026-11-13", 19, 55, 0))], now)
        .expect("the previous trading day's close is the freshness requirement");
    assert!(
        guard(dir.path(), "daytime", "5m", &[bar(et("2026-11-13", 15, 55, 0))], now).is_err(),
        "an older bar than the previous close is stale"
    );
    let context = crate::session_evaluation::SessionEvaluationContext::live(
        dir.path().to_str().unwrap(), "daytime", now, now, None,
    )
    .unwrap();
    assert_eq!(context.entry_allowed().unwrap_err(), "calendar_known_closed");
}

/// W2: the daytime job protects both the input line and the `1m` repair key, and the evaluation's
/// readiness coordinate names the same repair key.
#[test]
fn w2_daytime_protection_keys_and_readiness_coordinate_are_symmetric() {
    let dir = fixture("w125-p3-w2", &NOV, &[]);
    let state = state(dir.path());
    let root = dir.path().to_str().unwrap();
    let keys = job_protection_keys(&state, &job_config("daytime", "5m", "AAPL", "NAS"));
    let repair = order_coordinate(root, "AAPL", "self", "1m", "daytime").unwrap();
    let input = input_coordinate(root, "AAPL", "self", "5m", "daytime").unwrap();
    assert_eq!(input.session, "all_with_daytime");
    assert_eq!((repair.timeframe.as_str(), repair.session.as_str()), ("1m", "daytime"));
    assert_eq!(keys.len(), 2);
    assert!(keys.contains(&repair) && keys.contains(&input), "{keys:?}");
    // `minute_for` builds the coordinate for the very same session (no daytime filter left).
    let coordinate = crate::series_fetch::minute_coordinate("AAPL", "us-nasdaq", "daytime")
        .expect("the daytime selection runs 1m continuity repair");
    assert_eq!((coordinate.market, coordinate.session.as_str()), ("us", "daytime"));
    let request = watch_repair_request(&state, "AAPL", &coordinate.session, at(et("2026-11-12", 21, 0, 30))).unwrap();
    assert_eq!(request.key, repair);
    assert_eq!(super::super::realtime_demand::confirmed_listing(&request.key.axis, "", false), Some(coordinate.listing));
}

/// R5 + B2 + R2 on the daytime key.
#[test]
fn d528_request_span_trading_date_and_warmed_shortcut_follow_the_1440_minute_line() {
    let to = NaiveDate::from_ymd_opt(2026, 11, 12).unwrap();
    let days = |key: &Key, bars| (to - request_start(key, to, bars)).num_days();
    // (min_bars * minutes) / 1440 * 2 + 14
    assert_eq!(days(&daytime_key("1m"), 200), 14);
    assert_eq!(days(&daytime_key("5m"), 5000), 48);
    assert_eq!(days(&daytime_key("120m"), 200), 46);
    assert_eq!(days(&daytime_key("1m"), 1_000_000), 400);
    assert_eq!(days(&Key { session: "all".into(), ..daytime_key("5m") }, 5000), 66, "`all` keeps 960");
    assert!(!warmed_shortcut_allowed(&daytime_key("5m")));
    assert!(!warmed_shortcut_allowed(&daytime_key("1m")));

    let dir = fixture("w125-p3-b2", &NOV, &[]);
    let state = state(dir.path());
    // Thu 21:00 ET: the daytime trading date is already Friday.
    let now = at(et("2026-11-12", 21, 0, 0));
    let input = watch_input_request(&state, "AAPL", "self", "5m", "daytime", now, 100).unwrap();
    assert!(input.key.all_sessions_with_daytime() && !input.key.all_sessions());
    assert_eq!(input.to, NaiveDate::from_ymd_opt(2026, 11, 13).unwrap());
    assert_eq!((input.to - input.from).num_days(), 14);
    let repair = watch_repair_request(&state, "AAPL", "daytime", now).unwrap();
    assert_eq!((repair.key.timeframe.as_str(), repair.key.session.as_str()), ("1m", "daytime"));
    assert!(!repair.key.chronological_us_minutes());
}

/// R2 end to end on `"all_with_daytime"`: with a warm, complete-looking file and a readiness
/// proof the shortcut would answer from the stale file; the line must read the provider.
#[tokio::test]
async fn r2_the_daytime_line_with_readiness_reads_the_provider_not_the_warmed_file() {
    use crate::history_cache::test_ls::{et_epoch, model_with_daytime, serve, TEST_COORDINATOR};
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
    let dir = fixture("w125-p3-r2", &open_refs, &[]);
    let state = state(dir.path());
    // Wednesday 21:00 ET belongs to Thursday's trading date.
    let now = et_epoch(day.pred_opt().unwrap(), 21, 0) + 30;
    let model = model_with_daytime(day - chrono::Duration::days(25), day, now, 60);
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
                        state, "AAPL", "self", "1m", "daytime", at(when),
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

    let later = now + 600;
    model.now.store(later, std::sync::atomic::Ordering::SeqCst);
    let request = watch_input_request(&state, "AAPL", "self", "1m", "daytime", at(later), 100).unwrap();
    assert!(request.key.all_sessions_with_daytime());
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

/// N-r5-5: a scoped `daytime` feed (1m bars plus writer receipts) merges into the 5m daytime line.
/// Native 5m buckets that already settled come from stored history only; the forming bucket is
/// formed from the feed minutes, adopts the receipt clock, and ET midnight is no boundary.
#[test]
fn n_r5_5_daytime_feed_minutes_and_receipts_merge_across_midnight() {
    let closed = Candle::new(et("2026-11-13", 21, 0, 0), 1.0, 1.0, 1.0, 1.0, 999.0);
    // (now, first feed minute, number of 1m feed bars, forming 5m bucket, expected volume)
    let cases = [
        ("weekly open Mon 20:02", et("2026-11-16", 20, 2, 30), et("2026-11-16", 19, 55, 0), 8, et("2026-11-16", 20, 0, 0), 3.0),
        ("before midnight 23:57", et("2026-11-16", 23, 57, 30), et("2026-11-16", 23, 50, 0), 8, et("2026-11-16", 23, 55, 0), 3.0),
        ("after midnight 00:02", et("2026-11-17", 0, 2, 30), et("2026-11-16", 23, 55, 0), 8, et("2026-11-17", 0, 0, 0), 3.0),
        ("last daytime bar 03:57", et("2026-11-17", 3, 57, 30), et("2026-11-17", 3, 50, 0), 8, et("2026-11-17", 3, 55, 0), 3.0),
    ];
    for (name, now, first_minute, count, forming, volume) in cases {
        let minutes: Vec<Candle> = (0..count)
            .map(|i| Candle::new(first_minute + i * 60, 100.0 + i as f64, 101.0 + i as f64, 99.0, 100.5 + i as f64, 1.0))
            .filter(|bar| bar.ts <= now)
            .collect();
        // A closed-hours row never joins the line.
        let mut all_minutes = vec![closed];
        all_minutes.extend(minutes.iter().copied());
        let observed = at(now - 3);
        let feed = feed(&all_minutes, observed, "daytime");
        let store = vec![bar(forming - 600), bar(forming - 300)];
        let mut clocks: RowClocks = [(store[0].ts, 7)].into();
        let merged = merge_observed_minutes(store.clone(), &mut clocks, &all_minutes, "5m", &feed, "daytime", now)
            .unwrap_or_else(|e| panic!("{name}: {e}"));
        assert_eq!(&merged[..2], &store[..], "{name}: settled stored buckets are untouched");
        let formed = merged.iter().find(|c| c.ts == forming).unwrap_or_else(|| panic!("{name}: forming bucket {forming} merged"));
        assert_eq!(formed.volume, volume, "{name}");
        assert_eq!(clocks.get(&forming), Some(&observed.timestamp_millis()), "{name}: the receipt clock is adopted");
        assert!(merged.iter().all(|c| c.ts != closed.ts), "{name}: closed-hours rows are dropped");
        assert_eq!(merged.len(), 3, "{name}");
    }
    // Outside the line altogether (Friday 21:00 ET, closed) nothing is merged.
    let now = et("2026-11-13", 21, 2, 30);
    let minutes = [Candle::new(et("2026-11-13", 21, 0, 0), 1.0, 1.0, 1.0, 1.0, 1.0)];
    let feed = feed(&minutes, at(now - 3), "daytime");
    let stored = vec![bar(et("2026-11-13", 19, 55, 0))];
    let mut clocks = RowClocks::new();
    assert_eq!(merge_observed_minutes(stored.clone(), &mut clocks, &minutes, "5m", &feed, "daytime", now).unwrap(), stored);
    assert!(clocks.is_empty());
}

/// Volatility annualisation follows the line: 390 / 960 / 1,440 minutes a day.
#[test]
fn d528_volatility_annualisation_uses_the_1440_minute_line() {
    use super::portfolio_risk::MinuteSessionSpan::{self, Chronological, ChronologicalWithDaytime, Regular};
    let closes = [100.0, 101.0, 100.5, 102.0, 101.0, 103.0, 102.0, 104.0, 103.0, 105.0];
    let candles: Vec<Candle> = closes.iter().enumerate().map(|(i, c)| Candle::new(i as i64 * 300, *c, *c, *c, *c, 1.0)).collect();
    let run = |timeframe, span: MinuteSessionSpan| {
        super::portfolio_risk::volatility_target_quantity(&candles, 1000, timeframe, 20.0, 5, 10.0, span).unwrap()
    };
    let (regular, chronological, with_daytime) = (run("5m", Regular), run("5m", Chronological), run("5m", ChronologicalWithDaytime));
    assert!(((chronological.realised_annual_pct / regular.realised_annual_pct) - (192.0_f64 / 78.0).sqrt()).abs() < 1e-9);
    assert!(((with_daytime.realised_annual_pct / regular.realised_annual_pct) - (288.0_f64 / 78.0).sqrt()).abs() < 1e-9);
    assert!(with_daytime.quantity < chronological.quantity && chronological.quantity < regular.quantity);
    for timeframe in ["120m", "240m"] {
        let ratio = run(timeframe, ChronologicalWithDaytime).realised_annual_pct / run(timeframe, Chronological).realised_annual_pct;
        assert!((ratio - 1.5_f64.sqrt()).abs() < 1e-9, "{timeframe}: {ratio}");
    }
    for span in [Regular, Chronological, ChronologicalWithDaytime] {
        assert_eq!(run("1d", span).realised_annual_pct, run("1d", Regular).realised_annual_pct);
    }
    // The span is read from the input key, with unknown keys on the regular session.
    assert_eq!(MinuteSessionSpan::of(&daytime_key("5m")), ChronologicalWithDaytime);
    assert_eq!(MinuteSessionSpan::of(&Key { session: "all".into(), ..daytime_key("5m") }), Chronological);
    assert_eq!(MinuteSessionSpan::of(&Key { session: "regular".into(), ..daytime_key("5m") }), Regular);
}
