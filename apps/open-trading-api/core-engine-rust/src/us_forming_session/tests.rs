//! Offline synthetic WTS calendar -> real B desk_context -> F contract, no network.
use super::*;
use crate::calendar_contract::{boundary_proof_id, BoundaryOverrides, BoundaryWindow, Contract};
use crate::wts_calendar::types::{CalendarState, MarketCalendarEntry};
use crate::us_session_authority::desk_context;
use std::{
    fs,
    path::PathBuf,
    sync::atomic::{AtomicU64, Ordering},
};
static ID: AtomicU64 = AtomicU64::new(0);
struct Fixture(PathBuf);
impl Fixture {
    fn new(entries: Vec<MarketCalendarEntry>) -> Self {
        let root = std::env::temp_dir().join(format!(
            "n15-f-contract-{}-{}",
            std::process::id(),
            ID.fetch_add(1, Ordering::Relaxed)
        ));
        let result = Self(root);
        result.publish(entries);
        result
    }
    fn publish(&self, entries: Vec<MarketCalendarEntry>) {
        crate::wts_calendar::write_fixture(&self.0, entries);
    }
    fn context(&self, at: i64) -> Result<DeskAuthorityContext> {
        desk_context(
            self.0.to_str().unwrap(),
            "NAS",
            at,
            &[crate::us_session::at(at).trading_date],
        )
    }
    fn at(&self, at: &str) -> FormingSession {
        from_context("AAPL", &self.context(epoch(at)).unwrap()).unwrap()
    }
}
impl Drop for Fixture {
    fn drop(&mut self) {
        fs::remove_dir_all(&self.0).unwrap();
    }
}
fn epoch(s: &str) -> i64 {
    DateTime::parse_from_rfc3339(s).unwrap().timestamp()
}
fn date(s: &str) -> NaiveDate {
    NaiveDate::parse_from_str(s, "%Y-%m-%d").unwrap()
}
fn entry(day: &str, state: CalendarState) -> MarketCalendarEntry {
    let mut e = crate::candle_expectations::tests::entry("us", "regular", date(day), state);
    e.basis = state.basis().into();
    e
}
fn open(day: &str) -> MarketCalendarEntry {
    entry(day, CalendarState::ConfirmedOpen)
}
fn override_entry(day: &str, windows: &[(&str, &str, &str)]) -> MarketCalendarEntry {
    let mut e = open(day);
    let mut b = BoundaryOverrides {
        suppressed_windows: vec![],
        timezone: "America/New_York".into(),
        windows: windows
            .iter()
            .map(|(code, start, end)| BoundaryWindow {
                window_code: (*code).into(),
                start: (*start).into(),
                end: (*end).into(),
            })
            .collect(),
        candle_slot_contract_sha256: Contract::load().unwrap().sha256,
        boundary_proof_id: String::new(),
    };
    b.boundary_proof_id = boundary_proof_id(
        "us",
        "regular",
        &e.date,
        &b,
        &e.proof
            .source_refs
            .iter()
            .cloned()
            .zip(e.proof.source_row_hashes.iter().cloned())
            .collect::<Vec<_>>(),
    );
    e.boundary_overrides = Some(b);
    e
}
fn request(to: Option<&str>) -> AttachmentRequest<'static> {
    AttachmentRequest {
        period: "D",
        include_today: true,
        explicit_to: to.map(date),
    }
}
#[test]
fn n15_f_four_edges_replace_identity_and_prefix_key() {
    let f = Fixture::new(vec![open("2026-09-14"), open("2026-09-15")]);
    for (edge, before_code, after_code) in [
        ("04:00:00", SessionCode::Daytime, SessionCode::Premarket),
        ("09:30:00", SessionCode::Premarket, SessionCode::Regular),
        ("16:00:00", SessionCode::Regular, SessionCode::After),
        ("20:00:00", SessionCode::After, SessionCode::Daytime),
    ] {
        let at = epoch(&format!("2026-09-14T{edge}-04:00"));
        let before = from_context("AAPL", &f.context(at - 1).unwrap()).unwrap();
        let after = from_context("AAPL", &f.context(at).unwrap()).unwrap();
        assert_eq!(before.identity.session_code, before_code);
        assert_eq!(after.identity.session_code, after_code);
        assert_ne!(before.identity, after.identity);
        assert_ne!(before.preservation_key, after.preservation_key);
        assert_eq!(before.valid_until, at);
        assert_eq!(after.identity.session_start_ts, Some(at));
        assert_eq!(
            after.prefix_window,
            Some(UtcWindow {
                window_start: at,
                window_end: at
            })
        );
        assert!(after.minute_queries.is_empty());
    }
}
#[test]
fn n15_f_midnight_keeps_identity_and_queries_both_et_dates() {
    let f = Fixture::new(vec![open("2026-09-15")]);
    let before = f.at("2026-09-14T23:59:59-04:00");
    let at_midnight = f.at("2026-09-15T00:00:00-04:00");
    let after = f.at("2026-09-15T00:00:17-04:00");
    assert_eq!(before.identity, after.identity);
    assert_eq!(before.preservation_key, after.preservation_key);
    assert_eq!(after.identity.trading_date, Some(date("2026-09-15")));
    assert_eq!(after.display_time, Some(epoch("2026-09-15T00:00:00Z")));
    assert_eq!(
        after.session_window,
        Some(UtcWindow {
            window_start: epoch("2026-09-14T20:00:00-04:00"),
            window_end: epoch("2026-09-15T04:00:00-04:00")
        })
    );
    assert_eq!(at_midnight.minute_queries.len(), 1); // half-open: no empty second leg
    assert_eq!(
        after.minute_queries,
        vec![
            MinuteQueryWindow {
                et_date: date("2026-09-14"),
                utc: UtcWindow {
                    window_start: epoch("2026-09-14T20:00:00-04:00"),
                    window_end: at_midnight.as_of
                }
            },
            MinuteQueryWindow {
                et_date: date("2026-09-15"),
                utc: UtcWindow {
                    window_start: at_midnight.as_of,
                    window_end: after.as_of
                }
            },
        ]
    );
    let wire = serde_json::to_value(after.identity).unwrap();
    assert_eq!(wire.as_object().unwrap().len(), 7);
    assert_eq!(wire["period"], "D");
}
#[test]
fn n15_f_twenty_new_trade_date_future_label_and_official_duplicate() {
    let f = Fixture::new(vec![open("2026-09-14"), open("2026-09-15")]);
    let before = f.at("2026-09-14T19:59:59-04:00");
    let after = f.at("2026-09-14T20:00:01-04:00");
    assert_ne!(before.identity.trading_date, after.identity.trading_date);
    // Winter uses the same next trading-date label without an offset hack.
    let winter = Fixture::new(vec![open("2026-01-16")]);
    let future = winter.at("2026-01-15T20:00:01-05:00");
    // A UTC label need not be in the future epoch; its DATE is ahead of ET.
    assert_eq!(future.display_time, Some(epoch("2026-01-16T00:00:00Z")));
    for to in [None, Some("2026-09-14"), Some("2026-09-15")] {
        assert_eq!(
            attachment_decision(&after, request(to), &[]),
            AttachmentDecision::Eligible
        );
    }
    let mut official = DailyKey {
        symbol: "AAPL".into(),
        period: DailyPeriod::D,
        trading_date: date("2026-09-14"),
    };
    assert_eq!(
        attachment_decision(&after, request(None), &[official.clone()]),
        AttachmentDecision::Eligible
    );
    official.trading_date = date("2026-09-15");
    assert_eq!(
        attachment_decision(&after, request(None), &[official.clone()]),
        AttachmentDecision::OfficialDailyExists
    );
    official.symbol = "MSFT".into();
    assert_eq!(
        attachment_decision(&after, request(None), &[official]),
        AttachmentDecision::Eligible
    );
}
#[test]
fn n15_f_historical_to_opt_out_and_non_daily() {
    let f = Fixture::new(vec![open("2026-09-15")]);
    for at in [
        "2026-09-14T20:01:00-04:00",
        "2026-09-15T00:01:00-04:00",
        "2026-09-15T10:00:00-04:00",
    ] {
        let s = f.at(at);
        assert_eq!(
            attachment_decision(&s, request(Some("2026-09-13")), &[]),
            AttachmentDecision::HistoricalTo
        );
        assert_eq!(
            attachment_decision(
                &s,
                AttachmentRequest {
                    include_today: false,
                    ..request(None)
                },
                &[]
            ),
            AttachmentDecision::TodayExcluded
        );
        for period in ["W", "M", "Y", "1m"] {
            assert_eq!(
                attachment_decision(
                    &s,
                    AttachmentRequest {
                        period,
                        ..request(None)
                    },
                    &[]
                ),
                AttachmentDecision::NotDaily
            );
        }
    }
}
#[test]
fn n15_f_calendar_absence_closed_and_unverified_do_not_hide_observations() {
    let f = Fixture::new(vec![]);
    let at = epoch("2026-09-07T10:00:00-04:00");
    let original = from_context("AAPL", &f.context(at).unwrap()).unwrap();
    assert_eq!(original.identity.session_code, SessionCode::Regular);
    assert_eq!(original.session_window.unwrap().window_start, epoch("2026-09-07T09:30:00-04:00"));
    for state in [CalendarState::ConfirmedClosed, CalendarState::Unverified] {
        f.publish(vec![entry("2026-09-07", state)]);
        let received = from_context("AAPL", &f.context(at).unwrap()).unwrap();
        assert_eq!(received.identity, original.identity);
        assert_eq!(received.prefix_window, original.prefix_window);
        assert_eq!(received.preservation_key, original.preservation_key);
        assert_eq!(attachment_decision(&received, request(None), &[]), AttachmentDecision::Eligible);
    }
}
#[test]
fn n15_f_early_close_uses_complete_override_and_new_identity() {
    let f = Fixture::new(vec![override_entry(
        "2026-11-27",
        &[
            ("regular", "09:30:00", "13:00:00"),
            ("after", "13:00:00", "17:00:00"),
        ],
    )]);
    let regular = f.at("2026-11-27T12:59:59-05:00");
    let after = f.at("2026-11-27T13:00:00-05:00");
    assert_eq!(regular.session_window.unwrap().window_end, after.as_of);
    assert_ne!(regular.identity, after.identity);
    assert_eq!(after.identity.session_code, SessionCode::After);
    let closed = f.at("2026-11-27T17:00:00-05:00");
    assert_eq!(closed.identity.session_code, SessionCode::Closed);
    assert_ne!(after.identity, closed.identity);
    assert!(closed.preservation_key.is_none());
    assert!(f.at("2026-11-27T08:00:00-05:00").prefix_window.is_none());
}
#[test]
fn n15_f_dst_transition_dates_use_absolute_windows_and_calendar() {
    // Deliberately injected Sunday-open calendar tests DST window arithmetic,
    // not a claim that the market trades Sundays. Closed cases follow below.
    for (day, start, end, hours) in [
        (
            "2026-03-08",
            "2026-03-07T20:00:00-05:00",
            "2026-03-08T04:00:00-04:00",
            7,
        ),
        (
            "2026-11-01",
            "2026-10-31T20:00:00-04:00",
            "2026-11-01T04:00:00-05:00",
            9,
        ),
    ] {
        let f = Fixture::new(vec![open(day)]);
        let s = from_context("AAPL", &f.context(epoch(end) - 1).unwrap()).unwrap();
        assert_eq!(
            s.session_window,
            Some(UtcWindow {
                window_start: epoch(start),
                window_end: epoch(end)
            })
        );
        assert_eq!(epoch(end) - epoch(start), hours * 3600);
        assert_eq!(s.minute_queries.len(), 2);
        assert_eq!(
            s.minute_queries
                .iter()
                .map(|q| q.utc.window_end - q.utc.window_start)
                .sum::<i64>(),
            hours * 3600 - 1
        );
        f.publish(vec![entry(day, CalendarState::RuleProjectedClosed)]);
        assert_eq!(from_context("AAPL", &f.context(epoch(end) - 1).unwrap())
            .unwrap().session_window, s.session_window);
    }
    for (day, edge, start) in [
        (
            "2026-03-09",
            "2026-03-09T00:00:01-04:00",
            "2026-03-08T20:00:00-04:00",
        ),
        (
            "2026-11-02",
            "2026-11-02T00:00:01-05:00",
            "2026-11-01T20:00:00-05:00",
        ),
    ] {
        let f = Fixture::new(vec![open(day)]);
        assert_eq!(f.at(edge).identity.session_start_ts, Some(epoch(start)));
    }
}
#[test]
fn n15_f_calendar_revisions_preserve_identity_and_invalid_request_windows_rejected() {
    let mut e = open("2026-09-15");
    let f = Fixture::new(vec![open("2026-09-14"), e.clone()]);
    let at = epoch("2026-09-15T10:00:00-04:00");
    let c = f.context(at).unwrap();
    let original = from_context("AAPL", &c).unwrap();
    let wide = desk_context(
        f.0.to_str().unwrap(),
        "NAS",
        at,
        &["2026-09-14".into(), "2026-09-15".into()],
    )
    .unwrap();
    assert_ne!(c.calendar_generation, wide.calendar_generation);
    assert_eq!(
        original.preservation_key,
        from_context("AAPL", &wide).unwrap().preservation_key
    );
    for mutation in 0..3 {
        let mut bad = c.clone();
        match mutation {
            0 => bad.windows.clear(),
            1 => bad.windows.push(
                bad.windows
                    .iter()
                    .find(|w| w.session == "regular")
                    .unwrap()
                    .clone(),
            ),
            _ => bad.authority.valid_until = at,
        }
        assert!(from_context("AAPL", &bad).is_err(), "{mutation}");
    }
    e.proof.proof_id.push_str("-revision");
    f.publish(vec![e]);
    let revised = from_context("AAPL", &f.context(at).unwrap()).unwrap();
    assert_eq!(original.identity, revised.identity);
    assert_eq!(original.preservation_key, revised.preservation_key);
}
#[test]
fn n15_f_invalid_calendar_override_does_not_block_declared_windows() {
    for (day, at, boundary) in [
        ("2026-03-08", "2026-03-08T03:00:00-04:00", "02:30:00"),
        ("2026-11-01", "2026-11-01T03:00:00-05:00", "01:30:00"),
    ] {
        let f = Fixture::new(vec![override_entry(
            day,
            &[("daytime_current", boundary, "04:00:00")],
        )]);
        let c = f.context(epoch(at)).unwrap();
        assert_eq!(from_context("AAPL", &c).unwrap().session_window.unwrap().window_end, epoch(&format!("{day}T04:00:00{}", &at[at.len()-6..])));
    }
    let mut e = override_entry("2026-09-15", &[("regular", "09:30:00", "13:00:00")]);
    e.boundary_overrides
        .as_mut()
        .unwrap()
        .candle_slot_contract_sha256 = "0".repeat(64);
    let f = Fixture::new(vec![e]);
    let c = f.context(epoch("2026-09-15T10:00:00-04:00")).unwrap();
    assert_eq!(from_context("AAPL", &c).unwrap().session_window.unwrap().window_end, epoch("2026-09-15T16:00:00-04:00"));
}
