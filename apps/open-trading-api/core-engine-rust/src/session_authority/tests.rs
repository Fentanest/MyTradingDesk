//! Domestic authority against synthetic WTS calendar rows and the checked-in
//! domestic session contract. No provider, broker or wall-clock decision.
use super::*;
use crate::calendar_contract::{boundary_proof_id, BoundaryOverrides, BoundaryWindow};
use crate::wts_calendar::types::{CalendarState, MarketCalendarEntry};
use chrono::NaiveDate;
use std::{
    fs,
    path::PathBuf,
    sync::atomic::{AtomicU64, Ordering},
};

static ID: AtomicU64 = AtomicU64::new(0);
struct Temp(PathBuf);
impl Temp {
    fn new() -> Self {
        let path = std::env::temp_dir().join(format!(
            "l7-e1-kr-{}-{}",
            std::process::id(),
            ID.fetch_add(1, Ordering::Relaxed)
        ));
        Self(path)
    }
    fn publish(&self, entries: Vec<MarketCalendarEntry>) {
        crate::wts_calendar::write_fixture(&self.0, entries);
    }
    fn at(&self, exchange: &str, s: &str) -> Authority {
        evaluate_kr(self.0.to_str().unwrap(), exchange, epoch(s), || {})
    }
}
impl Drop for Temp {
    fn drop(&mut self) {
        let _ = fs::remove_dir_all(&self.0);
    }
}
fn epoch(s: &str) -> i64 {
    DateTime::parse_from_rfc3339(s).unwrap().timestamp()
}
fn day(s: &str) -> NaiveDate {
    NaiveDate::parse_from_str(s, "%Y-%m-%d").unwrap()
}
fn kr_entry(venue: &str, date: &str, state: CalendarState) -> MarketCalendarEntry {
    crate::candle_expectations::tests::entry("kr", venue, day(date), state)
}
fn ordinary(venue: &str, date: &str) -> MarketCalendarEntry {
    let mut entry = kr_entry(venue, date, CalendarState::ConfirmedOpen);
    entry.source = "wts:official-calendar+kis:CTCA0903R/opnd_yn".into();
    entry.proof.kind = "wts-kis-ordinary-v1".into();
    entry
}
fn override_entry(
    mut entry: MarketCalendarEntry,
    windows: &[(&str, &str, &str)],
) -> MarketCalendarEntry {
    let mut overrides = BoundaryOverrides {
        suppressed_windows: vec![],
        timezone: "Asia/Seoul".into(),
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
    overrides.boundary_proof_id = boundary_proof_id(
        "kr",
        &entry.venue,
        &entry.date,
        &overrides,
        &entry
            .proof
            .source_refs
            .iter()
            .cloned()
            .zip(entry.proof.source_row_hashes.iter().cloned())
            .collect::<Vec<_>>(),
    );
    entry.boundary_overrides = Some(overrides);
    entry
}

#[test]
fn kr_boundaries_follow_the_domestic_contract_per_exchange() {
    let temp = Temp::new();
    let date = "2026-09-14";
    temp.publish(vec![
        kr_entry("krx", date, CalendarState::RuleProjectedOpen),
        kr_entry("nxt", date, CalendarState::RuleProjectedOpen),
    ]);
    let kst = |clock: &str| format!("{date}T{clock}+09:00");
    // KRX phases.
    for (clock, want) in [
        ("08:29:59", None),
        ("08:30:00", Some("opening_auction")),
        ("08:59:59", Some("opening_auction")),
        ("09:00:00", Some("regular")),
        ("15:19:59", Some("regular")),
        ("15:20:00", Some("closing_auction")),
        ("15:29:59", Some("closing_auction")),
        ("15:30:00", None),
        ("15:39:59", None),
        ("15:40:00", Some("post_offhours_close")),
        ("15:59:59", Some("post_offhours_close")),
        ("16:00:00", Some("krx_aftermarket")),
        ("19:59:59", Some("krx_aftermarket")),
        ("20:00:00", None),
    ] {
        let answer = temp.at("KRX", &kst(clock));
        assert_eq!(answer.active_session.as_deref(), want, "KRX {clock}");
        assert_eq!(answer.state, if want.is_some() { "open" } else { "closed" });
        assert_eq!(answer.market, "kr");
        assert_eq!(answer.exchange, "KRX");
        assert_eq!(answer.trading_date.as_deref(), Some(date));
    }
    // NXT phases.
    for (clock, want) in [
        ("07:59:59", None),
        ("08:00:00", Some("pre")),
        ("08:49:59", Some("pre")),
        ("08:50:00", None),
        ("09:00:29", None),
        ("09:00:30", Some("main")),
        ("15:19:59", Some("main")),
        ("15:20:00", Some("restricted_order_entry")),
        ("15:29:59", Some("restricted_order_entry")),
        ("15:30:00", Some("after")),
        ("19:59:59", Some("after")),
        ("20:00:00", None),
    ] {
        let answer = temp.at("NXT", &kst(clock));
        assert_eq!(answer.active_session.as_deref(), want, "NXT {clock}");
    }
    // Unified prefers the KRX phase whenever KRX trades.
    for (clock, want) in [
        ("08:00:00", Some("pre")),
        ("08:30:00", Some("opening_auction")),
        ("08:50:00", Some("opening_auction")),
        ("09:00:29", Some("regular")),
        ("15:20:00", Some("closing_auction")),
        ("15:30:00", Some("after")),
        ("15:40:00", Some("post_offhours_close")),
        ("16:00:00", Some("krx_aftermarket")),
    ] {
        let answer = temp.at("UN", &kst(clock));
        assert_eq!(answer.active_session.as_deref(), want, "UN {clock}");
    }
    // Boundary truncation: the next contract edge wins over the 30-second cap.
    let before_open = temp.at("NXT", &kst("07:59:59"));
    assert_eq!(before_open.valid_until, epoch(&kst("08:00:00")));
    let before_main = temp.at("NXT", &kst("09:00:29"));
    assert_eq!(before_main.valid_until, epoch(&kst("09:00:30")));
    let before_close = temp.at("KRX", &kst("19:59:59"));
    assert_eq!(before_close.valid_until, epoch(&kst("20:00:00")));
    // Same session rechecks keep one hash; the next session changes it.
    let first = temp.at("UN", &kst("10:00:00"));
    let again = temp.at("UN", &kst("10:00:10"));
    assert_eq!(first.authority_generation, again.authority_generation);
    let next = temp.at("UN", &kst("15:20:00"));
    assert_ne!(first.authority_generation, next.authority_generation);
}

#[test]
fn kr_effective_selector_switches_legacy_single_price_to_aftermarket() {
    let temp = Temp::new();
    let legacy = "2026-09-13";
    let current = "2026-09-14";
    temp.publish(vec![
        kr_entry("krx", legacy, CalendarState::RuleProjectedOpen),
        kr_entry("krx", current, CalendarState::RuleProjectedOpen),
    ]);
    let legacy_after = temp.at("KRX", &format!("{legacy}T16:30:00+09:00"));
    assert_eq!(
        legacy_after.active_session.as_deref(),
        Some("post_offhours_single")
    );
    assert_eq!(
        temp.at("KRX", &format!("{legacy}T18:30:00+09:00"))
            .active_session,
        None
    );
    assert_eq!(
        temp.at("KRX", &format!("{current}T16:30:00+09:00"))
            .active_session
            .as_deref(),
        Some("krx_aftermarket")
    );
    assert_ne!(
        temp.at("KRX", &format!("{legacy}T10:00:00+09:00"))
            .authority_generation,
        temp.at("KRX", &format!("{current}T10:00:00+09:00"))
            .authority_generation
    );
}

#[test]
fn kr_holiday_unverified_missing_and_boundary_history() {
    let temp = Temp::new();
    let date = "2026-09-14";
    temp.publish(vec![
        kr_entry("krx", date, CalendarState::ConfirmedClosed),
        kr_entry("nxt", date, CalendarState::ConfirmedClosed),
    ]);
    let closed = temp.at("UN", &format!("{date}T10:00:00+09:00"));
    assert_eq!(closed.state, "closed");
    assert_eq!(closed.reason, "calendar_closed");
    assert_eq!(closed.calendar_state, Some(CalendarState::ConfirmedClosed));
    assert_eq!(closed.basis.as_deref(), Some("confirmed"));
    assert_eq!(closed.active_session, None);
    assert_eq!(closed.valid_until, epoch(&format!("{date}T10:00:30+09:00")));

    temp.publish(vec![]);
    let missing = temp.at("UN", &format!("{date}T10:00:00+09:00"));
    assert_eq!(missing.state, "unknown");
    assert_eq!(missing.reason, "calendar_unverified");
    assert_eq!(missing.calendar_state, None);
    assert_eq!(missing.basis, None);
    assert_eq!(missing.authority_generation, None);
    assert!(missing.slot_generation.is_some());

    temp.publish(vec![
        kr_entry("krx", date, CalendarState::Unverified),
        kr_entry("nxt", date, CalendarState::Unverified),
    ]);
    let unverified = temp.at("UN", &format!("{date}T10:00:00+09:00"));
    assert_eq!(unverified.state, "unknown");
    assert_eq!(unverified.calendar_state, Some(CalendarState::Unverified));
    assert_eq!(unverified.basis.as_deref(), Some("unverified"));

    // A confirmed ordinary KRX date without ordinary/boundary proof is not
    // promoted (same rule the gateway order projection applies).
    temp.publish(vec![
        kr_entry("krx", date, CalendarState::ConfirmedOpen),
        kr_entry("nxt", date, CalendarState::RuleProjectedOpen),
    ]);
    let history = temp.at("KRX", &format!("{date}T10:00:00+09:00"));
    assert_eq!(history.state, "unknown");
    assert_eq!(history.reason, "boundary_history_unverified");
    assert_eq!(history.calendar_state, Some(CalendarState::Unverified));
}

#[test]
fn kr_confirmed_ordinary_and_delayed_open_override() {
    let temp = Temp::new();
    let date = "2026-09-14";
    temp.publish(vec![ordinary("krx", date), ordinary("nxt", date)]);
    let regular = temp.at("KRX", &format!("{date}T10:00:00+09:00"));
    assert_eq!(regular.state, "open");
    assert_eq!(regular.active_session.as_deref(), Some("regular"));
    assert_eq!(regular.calendar_state, Some(CalendarState::ConfirmedOpen));
    assert_eq!(regular.basis.as_deref(), Some("confirmed"));

    // Special-day complete replacement (delayed open): 09:30 KRX auction,
    // 10:00 KRX regular, 10:00:30 NXT main, 15:40 NXT after execution.
    temp.publish(vec![
        override_entry(
            kr_entry("krx", date, CalendarState::ConfirmedOpen),
            &[
                ("opening_auction", "09:30:00", "10:00:00"),
                ("regular", "10:00:00", "15:20:00"),
                ("closing_auction", "15:20:00", "15:30:00"),
            ],
        ),
        override_entry(
            kr_entry("nxt", date, CalendarState::ConfirmedOpen),
            &[
                ("main", "10:00:30", "15:20:00"),
                ("after_execution", "15:40:00", "20:00:00"),
            ],
        ),
    ]);
    let delayed = temp.at("UN", &format!("{date}T09:00:00+09:00"));
    assert_eq!(delayed.state, "closed");
    assert_eq!(delayed.reason, "outside_session_window");
    assert_eq!(delayed.active_session, None);
    assert_eq!(
        delayed.valid_until,
        epoch(&format!("{date}T09:00:30+09:00"))
    );
    assert_eq!(
        temp.at("UN", &format!("{date}T09:35:00+09:00"))
            .active_session
            .as_deref(),
        Some("opening_auction")
    );
    assert_eq!(
        temp.at("UN", &format!("{date}T10:00:20+09:00"))
            .active_session
            .as_deref(),
        Some("regular")
    );
    assert_eq!(
        temp.at("UN", &format!("{date}T15:25:00+09:00"))
            .active_session
            .as_deref(),
        Some("closing_auction")
    );
    assert_eq!(
        temp.at("UN", &format!("{date}T15:45:00+09:00"))
            .active_session
            .as_deref(),
        Some("after")
    );
}

#[test]
fn us_wire_field_order_stays_byte_compatible() {
    let temp = Temp::new();
    temp.publish(vec![crate::candle_expectations::tests::entry(
        "us",
        "regular",
        day("2026-09-14"),
        CalendarState::RuleProjectedOpen,
    )]);
    let answer = evaluate_us(
        temp.0.to_str().unwrap(),
        "NAS",
        epoch("2026-09-14T10:00:00-04:00"),
        || {},
    );
    let text = serde_json::to_string(&answer).unwrap();
    let keys = [
        "schema_version",
        "market",
        "exchange",
        "state",
        "reason",
        "as_of",
        "valid_until",
        "active_session",
        "trading_date",
        "session_start_ts",
        "calendar_state",
        "basis",
        "slot_generation",
        "calendar_generation",
        "authority_generation",
    ];
    let mut previous = 0;
    for key in keys {
        let marker = format!("\"{key}\":");
        let position = text.find(&marker).unwrap_or_else(|| panic!("missing {key}"));
        assert!(position >= previous, "field order changed at {key}");
        previous = position;
    }
}

#[test]
fn kr_and_us_share_the_public_wire_fixture_shape() {
    let fixture: serde_json::Value = serde_json::from_slice(include_bytes!(
        "../../../contracts/fixtures/session-authority-v1/wire.json"
    ))
    .unwrap();
    let cases = fixture["cases"].as_array().unwrap();
    let us = cases
        .iter()
        .filter(|case| case["response"]["market"] == "us")
        .count();
    let kr = cases
        .iter()
        .filter(|case| case["response"]["market"] == "kr")
        .count();
    assert_eq!(us, 5);
    assert!(kr >= 5);
    let temp = Temp::new();
    for case in cases.iter().filter(|case| case["response"]["market"] == "kr") {
        let response = &case["response"];
        let id = case["id"].as_str().unwrap();
        let exchange = response["exchange"].as_str().unwrap();
        let as_of = response["as_of"].as_i64().unwrap();
        let date = response["trading_date"].as_str().unwrap_or("2026-09-14");
        let entries = match id {
            "kr_unknown" => vec![],
            "kr_closed" => vec![
                kr_entry("krx", date, CalendarState::ConfirmedClosed),
                kr_entry("nxt", date, CalendarState::ConfirmedClosed),
            ],
            _ => match exchange {
                "KRX" => vec![kr_entry("krx", date, CalendarState::RuleProjectedOpen)],
                "NXT" => vec![kr_entry("nxt", date, CalendarState::RuleProjectedOpen)],
                _ => vec![
                    kr_entry("krx", date, CalendarState::RuleProjectedOpen),
                    kr_entry("nxt", date, CalendarState::RuleProjectedOpen),
                ],
            },
        };
        temp.publish(entries);
        let actual = serde_json::to_value(evaluate_kr(
            temp.0.to_str().unwrap(),
            exchange,
            as_of,
            || {},
        ))
        .unwrap();
        assert_eq!(
            actual.as_object().unwrap().keys().collect::<Vec<_>>(),
            response.as_object().unwrap().keys().collect::<Vec<_>>(),
            "{id} keys"
        );
        for key in [
            "schema_version",
            "market",
            "exchange",
            "state",
            "reason",
            "as_of",
            "valid_until",
            "active_session",
            "trading_date",
            "session_start_ts",
            "calendar_state",
            "basis",
        ] {
            assert_eq!(actual[key], response[key], "{id} {key}");
        }
        for key in [
            "slot_generation",
            "calendar_generation",
            "authority_generation",
        ] {
            assert_eq!(actual[key].is_null(), response[key].is_null(), "{id} {key}");
        }
    }
}

#[tokio::test]
async fn shared_route_selects_market_and_rejects_unknowns() {
    let temp = Temp::new();
    temp.publish(vec![
        kr_entry("krx", "2026-09-14", CalendarState::RuleProjectedOpen),
        kr_entry("nxt", "2026-09-14", CalendarState::RuleProjectedOpen),
    ]);
    let at = epoch("2026-09-14T10:00:00+09:00");
    fn clock() -> i64 {
        1789347600
    }
    let app = routes_with_clock::<()>(temp.0.to_str().unwrap().into(), clock);
    assert_eq!(at, clock());
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let addr = listener.local_addr().unwrap();
    let task = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
    let client = reqwest::Client::new();
    for (query, status) in [
        ("?market=kr&exchange=UN", 200),
        ("?market=kr&exchange=KRX", 200),
        ("?market=kr&exchange=NAS", 400),
        ("?market=us&exchange=NAS", 200),
        ("?market=xx&exchange=KRX", 400),
    ] {
        let response = client
            .get(format!("http://{addr}/api/session-authority{query}"))
            .send()
            .await
            .unwrap();
        assert_eq!(response.status().as_u16(), status, "{query}");
        assert_eq!(response.headers()["cache-control"], "no-store");
    }
    task.abort();
}
