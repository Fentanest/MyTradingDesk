//! N15-R3-5 provider-D producer. Offline: synthetic B snapshot, synthetic
//! typed observation of the rendered base D; no broker, clock or writer.
use super::*;
use crate::us_session_authority::{Authority, DeskAuthorityContext, DeskSessionWindow};
pub(crate) fn epoch(s: &str) -> i64 {
    chrono::DateTime::parse_from_rfc3339(s).unwrap().timestamp()
}
pub(crate) fn context(start: i64, at: i64, code: &str) -> DeskAuthorityContext {
    let date = crate::us_session::at(start).trading_date;
    let mut authority = Authority::empty("NAS", at, "open", "synthetic");
    authority.valid_until = at + 30;
    authority.trading_date = Some(date.clone());
    authority.active_session = Some(code.into());
    authority.session_start_ts = Some(start);
    authority.authority_generation = Some("authority:1".into());
    authority.calendar_generation = Some("calendar:1".into());
    authority.slot_generation = Some("slot:1".into());
    authority.calendar_state = Some(crate::wts_calendar::types::CalendarState::ConfirmedOpen);
    DeskAuthorityContext {
        authority,
        windows: vec![DeskSessionWindow {
            trading_date: date,
            session: code.into(),
            session_start_ts: start,
            end_ts: at + 3600,
            calendar_generation: "calendar:1".into(),
            slot_generation: "slot:1".into(),
        }],
        slot_generation: "slot:1".into(),
        calendar_generation: "calendar:1".into(),
    }
}

fn session(code: &str, start: &str, at_offset: i64) -> FormingSession {
    let start = epoch(start);
    crate::us_forming_session::from_context("AAPL", &context(start, start + at_offset, code))
        .unwrap()
}

fn day(date: &str) -> i64 {
    epoch(&format!("{date}T00:00:00Z"))
}

fn present(date: &str) -> ProviderDailyObservation {
    ProviderDailyObservation {
        current_state: "present".into(),
        current_finality: "forming".into(),
        daily_leg: "bars".into(),
        quote_seed: "not_applicable".into(),
        captured_at: Some(epoch("2026-09-09T13:40:00Z")),
        state_as_of: Some(epoch("2026-09-09T13:40:05Z")),
        current_row: Some(ProviderDailyRow {
            ts: day(date),
            trading_date: Some(date.into()),
            ohlcv: [69.0, 72.0, 67.0, 70.0, 10.0],
            origin: None,
        }),
    }
}

/// F-6 (1): regular and after both reuse the provider D; the after session is
/// the display session only and the price basis stays the regular one.
#[test]
fn n15_f_r35_after_is_the_display_session_and_price_basis_stays_regular() {
    for (code, start) in [
        ("regular", "2026-09-09T09:30:00-04:00"),
        ("after", "2026-09-09T16:00:00-04:00"),
    ] {
        let session = session(code, start, 600);
        let display = produce(&session, &present("2026-09-09")).unwrap();
        assert_eq!(display.identity.session_code, code);
        assert_eq!(display.identity.trading_date, "2026-09-09");
        assert_eq!(display.bar_kind, DisplayBarKind::ProviderUnsettled);
        assert_eq!(display.price_basis, "official_regular");
        assert_eq!(display.state, "forming");
        assert_eq!(display.reason.as_deref(), Some("provider_unsettled"));
        let bar = display.forming_bar.as_ref().unwrap();
        assert_eq!(bar.time, day("2026-09-09"));
        assert_eq!(
            [bar.open, bar.high, bar.low, bar.close, bar.volume],
            [69.0, 72.0, 67.0, 70.0, 10.0]
        );
        // The provider's own acquisition time; never a trade time, never the
        // base's determination time, and data_as_of is not invented.
        assert_eq!(display.observed_at, epoch("2026-09-09T13:40:00Z"));
        assert_eq!(display.data_as_of, None);
        // The display window is the active session's; no reason names an
        // after-hours cumulative value.
        assert_eq!(display.window_start, epoch(start));
        let reason = display.reason.unwrap();
        assert!(!reason.contains("after") && !reason.contains("cumulative"));
    }
}

/// F-6 (2): the quote seed is its own kind with its own capture time and is
/// never reported as a provider TR row.
#[test]
fn n15_f_r35_quote_seed_keeps_its_kind_and_real_capture_time() {
    let session = session("after", "2026-09-09T16:00:00-04:00", 600);
    let mut seeded = present("2026-09-09");
    seeded.current_state = "seeded".into();
    seeded.current_finality = "provisional".into();
    seeded.quote_seed = "applied".into();
    seeded.daily_leg = "no_row".into();
    seeded.captured_at = Some(epoch("2026-09-09T15:33:00Z"));
    seeded.current_row.as_mut().unwrap().origin = Some("quote_seed".into());
    let display = produce(&session, &seeded).unwrap();
    assert_eq!(display.bar_kind, DisplayBarKind::QuoteSeed);
    assert_ne!(display.bar_kind, DisplayBarKind::ProviderUnsettled);
    assert_eq!(display.reason.as_deref(), Some("quote_seed_provisional"));
    assert_eq!(display.observed_at, epoch("2026-09-09T15:33:00Z"));
    assert_ne!(display.observed_at, seeded.state_as_of.unwrap());
    assert_eq!(display.price_basis, "official_regular");
    // The row origin alone also marks a seed (the base labels it per row).
    let mut by_origin = present("2026-09-09");
    by_origin.current_row.as_mut().unwrap().origin = Some("quote_seed".into());
    assert_eq!(
        produce(&session, &by_origin).unwrap().bar_kind,
        DisplayBarKind::QuoteSeed
    );
}

/// F-6 (2): no-row and error outcomes of the provider leg and the seed are
/// authority states: explicit reasons, no value, the observation time of the
/// state, and a legacy base keeps its current-bar token.
#[test]
fn n15_f_r35_no_row_and_error_are_reported_as_authority_states() {
    let session = session("regular", "2026-09-09T09:30:00-04:00", 600);
    for (leg, seed, reason) in [
        ("error", "no_row", "provider_error"),
        ("error", "error", "provider_error"),
        ("error", "not_applicable", "provider_error"),
        ("no_row", "error", "quote_seed_error"),
        ("bars", "error", "quote_seed_error"),
        ("no_row", "no_row", "provider_no_row"),
        ("bars", "no_row", "provider_no_row"),
        ("no_row", "not_applicable", "provider_no_row"),
        ("skipped", "", "provider_current_bar_missing_retryable"),
        ("", "", "provider_current_bar_missing_retryable"),
    ] {
        let observation = ProviderDailyObservation {
            current_state: "missing_retryable".into(),
            daily_leg: leg.into(),
            quote_seed: seed.into(),
            captured_at: None,
            state_as_of: Some(epoch("2026-09-09T13:40:05Z")),
            ..Default::default()
        };
        let display = produce(&session, &observation).unwrap();
        assert_eq!(display.state, "unavailable", "{leg}/{seed}");
        assert_eq!(display.reason.as_deref(), Some(reason), "{leg}/{seed}");
        assert!(display.forming_bar.is_none());
        assert_eq!(display.data_as_of, None);
        assert_eq!(display.observed_at, epoch("2026-09-09T13:40:05Z"));
        assert_eq!(display.bar_kind, DisplayBarKind::ProviderUnsettled);
    }
    // A seed state without a row is still the seed kind, never a TR row.
    let seeded_missing = ProviderDailyObservation {
        current_state: "seeded".into(),
        ..Default::default()
    };
    let display = produce(&session, &seeded_missing).unwrap();
    assert_eq!(display.bar_kind, DisplayBarKind::QuoteSeed);
    assert_eq!(
        display.reason.as_deref(),
        Some("provider_current_bar_missing")
    );
    // Unreported state (legacy base).
    let display = produce(&session, &ProviderDailyObservation::default()).unwrap();
    assert_eq!(
        display.reason.as_deref(),
        Some("provider_current_bar_unreported")
    );
    // Without any state time the request clock is the observation time.
    assert_eq!(display.observed_at, session.as_of);
}

/// A row is shown only for the session's own trading date and label, with a
/// finite value and a real capture time.
#[test]
fn n15_f_r35_value_needs_date_label_finite_values_and_capture_time() {
    let session = session("regular", "2026-09-09T09:30:00-04:00", 600);
    type Mutation = fn(&mut ProviderDailyObservation);
    let cases: [(&str, Mutation); 4] = [
        ("provider_daily_trading_date_mismatch", |o| {
            o.current_row.as_mut().unwrap().trading_date = Some("2026-09-08".into())
        }),
        ("display_label_mismatch", |o| {
            o.current_row.as_mut().unwrap().ts = day("2026-09-08")
        }),
        ("provider_value_invalid", |o| {
            o.current_row.as_mut().unwrap().ohlcv[3] = f64::NAN
        }),
        ("provider_captured_at_unreported", |o| o.captured_at = None),
    ];
    for (reason, mutate) in cases {
        let mut observation = present("2026-09-09");
        mutate(&mut observation);
        let display = produce(&session, &observation).unwrap();
        assert_eq!(display.reason.as_deref(), Some(reason));
        assert!(display.forming_bar.is_none(), "{reason}");
        assert_eq!(display.state, "unavailable");
    }
}

/// Only the regular/after sessions have a provider-D F; the own-feed sessions
/// and closed/unknown identities are refused (no provider value leaks there).
#[test]
fn n15_f_r35_provider_producer_refuses_own_feed_and_inactive_sessions() {
    for (code, start) in [
        ("premarket", "2026-09-09T04:00:00-04:00"),
        ("daytime", "2026-09-08T20:00:00-04:00"),
    ] {
        let session = session(code, start, 600);
        let error = produce(&session, &present("2026-09-09")).unwrap_err();
        assert_eq!(error.to_string(), "not_provider_session");
    }
}
