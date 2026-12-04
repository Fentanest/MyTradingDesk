//! Deterministic authorities and retained provider responses; no broker client.
use super::*;
use crate::calendar_contract::{boundary_proof_id, BoundaryOverrides, BoundaryWindow};

#[derive(Clone, Default)]
pub(crate) struct MemoryCalendar(
    pub(crate) BTreeMap<(String, String, NaiveDate), MarketCalendarEntry>,
);
impl Calendar for MemoryCalendar {
    fn entry(&self, market: &str, venue: &str, date: NaiveDate) -> Result<MarketCalendarEntry> {
        self.0
            .get(&(market.into(), venue.into(), date))
            .cloned()
            .context("calendar_unverified")
    }
}
fn date(s: &str) -> NaiveDate {
    NaiveDate::parse_from_str(s, "%Y%m%d").unwrap()
}
fn epoch(s: &str) -> i64 {
    DateTime::parse_from_rfc3339(s).unwrap().timestamp()
}
fn instant(s: &str) -> DateTime<Utc> {
    DateTime::from_timestamp(epoch(s), 0).unwrap()
}
fn contract() -> Contract {
    Contract::load().unwrap()
}
pub(crate) fn engine(calendar: MemoryCalendar) -> ExpectationEngine<MemoryCalendar> {
    ExpectationEngine::with_calendar(calendar, &crate::calendar_contract::contract_dir(), 60)
        .unwrap()
}
pub(crate) fn entry(
    market: &str,
    venue: &str,
    day: NaiveDate,
    state: CalendarState,
) -> MarketCalendarEntry {
    MarketCalendarEntry {
        basis: String::new(),
        market: market.into(),
        venue: venue.into(),
        date: day.format("%Y%m%d").to_string(),
        state,
        source: "injected-test-authority".into(),
        boundary_overrides: None,
        holiday_observation: None,
        proof: CalendarProof {
            import: None,
            official: None,
            proof_id: format!("test:{market}:{venue}:{day}:{state:?}"),
            kind: "deterministic_fixture".into(),
            provider_record_refs: vec![],
            raw_response_refs: vec![],
            request_hashes: vec![],
            response_hashes: vec![],
            end_proofs: vec![],
            source_refs: vec!["test-authority".into()],
            source_row_hashes: vec!["a".repeat(64)],
        },
    }
}
fn override_windows(
    mut e: MarketCalendarEntry,
    windows: Vec<BoundaryWindow>,
) -> MarketCalendarEntry {
    let mut b = BoundaryOverrides {
        suppressed_windows: Vec::new(),
        timezone: if e.market == "kr" {
            "Asia/Seoul"
        } else {
            "America/New_York"
        }
        .into(),
        windows,
        candle_slot_contract_sha256: contract().sha256,
        boundary_proof_id: String::new(),
    };
    b.boundary_proof_id = boundary_proof_id(
        &e.market,
        &e.venue,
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
fn clock(s: i64) -> String {
    if s == 86400 {
        "24:00:00".into()
    } else {
        let s = s.rem_euclid(86400);
        format!("{:02}:{:02}:{:02}", s / 3600, s / 60 % 60, s % 60)
    }
}
pub(crate) fn ordinary(market: &str, venue: &str, day: NaiveDate) -> MarketCalendarEntry {
    let e = entry(market, venue, day, CalendarState::ConfirmedOpen);
    if venue == "nxt" {
        return e;
    } // N1 independently certified ordinary NXT dates.
    let c = contract();
    let axis = if market == "us" { "us" } else { venue };
    let mut windows: Vec<_> = c.axes[axis]
        .iter()
        .filter(|w| w.emission == "Continuous")
        .map(|w| BoundaryWindow {
            window_code: w.code.clone(),
            start: clock(w.start.rem_euclid(86400)),
            end: clock(if w.end == 0 { 86400 } else { w.end }),
        })
        .collect();
    if venue == "krx" {
        let json: Value = serde_json::from_slice(
            &fs::read(
                crate::calendar_contract::contract_dir().join("domestic-session-contract.json"),
            )
            .unwrap(),
        )
        .unwrap();
        let declaration: Value = serde_json::from_slice(
            &fs::read(crate::calendar_contract::contract_dir().join("candle-slot-contract.json"))
                .unwrap(),
        )
        .unwrap();
        for w in declaration["candle_slot_windows"]["krx"]
            .as_array()
            .unwrap()
            .iter()
            .filter(|w| w["emission"] == "SinglePrintAtBoundary")
        {
            windows.push(BoundaryWindow {
                window_code: w["code"].as_str().unwrap().into(),
                start: clock(
                    json["boundaries"][w["start_boundary"].as_str().unwrap()]
                        .as_i64()
                        .unwrap(),
                ),
                end: clock(
                    json["boundaries"][w["end_boundary"].as_str().unwrap()]
                        .as_i64()
                        .unwrap(),
                ),
            });
        }
    }
    windows.sort_by(|a, b| a.start.cmp(&b.start));
    override_windows(e, windows)
}
impl MemoryCalendar {
    fn put(&mut self, e: MarketCalendarEntry) {
        self.0
            .insert((e.market.clone(), e.venue.clone(), date(&e.date)), e);
    }
}
fn normal_calendar(day: NaiveDate) -> MemoryCalendar {
    let mut c = MemoryCalendar::default();
    for (market, venue) in [("kr", "krx"), ("kr", "nxt"), ("us", "regular")] {
        c.put(ordinary(market, venue, day));
    }
    c
}
fn slots(outcome: SlotOutcome) -> Vec<Slot> {
    match outcome {
        SlotOutcome::Available { slots, .. } => slots,
        _ => panic!("{outcome:?}"),
    }
}

#[test]
fn slots_domestic_counts_gaps_auction_and_union() {
    let d = date("20260904");
    let e = engine(normal_calendar(d));
    for (interval, j, nx, un) in [
        ("1m", 381, 690, 691),
        ("3m", 128, 231, 232),
        ("5m", 77, 138, 139),
        ("15m", 27, 48, 48),
        ("30m", 14, 24, 24),
    ] {
        let jslots = slots(e.expected_slots("J", d, interval).unwrap());
        assert_eq!(jslots.len(), j, "J/{interval}");
        assert_eq!(
            slots(e.expected_slots("NX", d, interval).unwrap()).len(),
            nx,
            "NX/{interval}"
        );
        assert_eq!(
            slots(e.expected_slots("UN", d, interval).unwrap()).len(),
            un,
            "UN/{interval}"
        );
        let opening = jslots
            .iter()
            .find(|s| s.ts == epoch("2026-09-04T09:00:00+09:00"))
            .unwrap();
        assert_eq!(opening.provenance.len(), 2);
        let closing = jslots
            .iter()
            .find(|s| s.ts == epoch("2026-09-04T15:30:00+09:00"))
            .unwrap();
        assert_eq!(
            closing.provenance.len(),
            if matches!(interval, "15m" | "30m") {
                2
            } else {
                1
            }
        );
        assert!(matches!(closing.kind, SlotKind::SinglePrint { .. }));
        assert!(jslots
            .iter()
            .all(|s| s.ts >= opening.ts && s.ts <= closing.ts));
    }
    let un = slots(e.expected_slots("UN", d, "1m").unwrap());
    for time in [
        "08:50:00", "08:59:00", "15:20:00", "15:29:00", "15:31:00", "15:39:00",
    ] {
        let ts = epoch(&format!("2026-09-04T{time}+09:00"));
        assert!(!un.iter().any(|s| s.ts == ts), "{time}");
    }
}

#[test]
fn slots_partial_kind_policy_grace_and_boundary_fixed_normalization() {
    let d = date("20260904");
    let e = engine(normal_calendar(d));
    let nx = slots(e.expected_slots("NX", d, "1m").unwrap());
    let partial = nx
        .iter()
        .find(|s| s.ts == epoch("2026-09-04T09:00:00+09:00"))
        .unwrap();
    assert!(matches!(
        partial.kind,
        SlotKind::Partial {
            covered_seconds: 30,
            ..
        }
    ));
    assert_eq!(partial.partial_policy("LS"), PartialPolicy::Required);
    assert_eq!(partial.settled_at, partial.ts_end + 60);
    assert!(matches!(
        nx.iter().find(|s| s.ts == partial.ts + 60).unwrap().kind,
        SlotKind::Full
    ));
    let three = slots(e.expected_slots("J", d, "3m").unwrap());
    let last = &three[three.len() - 2];
    assert!(matches!(
        last.kind,
        SlotKind::Partial {
            covered_seconds: 120,
            ..
        }
    ));
    assert_eq!(last.ts, epoch("2026-09-04T15:18:00+09:00"));
    assert_eq!(
        boundary_fixed_start(
            last.ts_end,
            "3m",
            three[0].ts,
            Some(three[three.len() - 3].ts_end)
        )
        .unwrap(),
        last.ts
    );
    assert_ne!(last.ts_end - 180, last.ts);
    let fifteen = slots(e.expected_slots("J", d, "15m").unwrap());
    assert_eq!(
        fifteen[fifteen.len() - 2].partial_policy("LS"),
        PartialPolicy::OptionalOrMerged
    );
    assert_eq!(
        fifteen[fifteen.len() - 2].partial_policy("KIS"),
        PartialPolicy::Required
    );
    let un = slots(e.expected_slots("UN", d, "15m").unwrap());
    let tail = un
        .iter()
        .find(|s| s.ts == epoch("2026-09-04T15:15:00+09:00"))
        .unwrap();
    assert_eq!(
        tail.partial_policy("LS"),
        PartialPolicy::Required,
        "NXT default must not inherit KRX merging"
    );
}

#[test]
fn slots_us_sessions_dst_both_directions_and_daytime_wrap() {
    for (day, offset) in [
        ("20260306", "-05:00"),
        ("20260309", "-04:00"),
        ("20261030", "-04:00"),
        ("20261102", "-05:00"),
    ] {
        let d = date(day);
        let e = engine(normal_calendar(d));
        for (session, count) in [
            ("daytime", 480),
            ("premarket", 330),
            ("regular", 390),
            ("after", 240),
        ] {
            let got = slots(e.expected_slots(session, d, "1m").unwrap());
            assert_eq!(got.len(), count, "{day}/{session}");
            if session == "regular" {
                assert_eq!(got[0].ts, epoch(&format!("{d}T09:30:00{offset}")));
            }
            if session == "daytime" {
                assert_eq!(
                    got[0].ts,
                    epoch(&format!("{}T20:00:00{offset}", d.pred_opt().unwrap()))
                );
            }
        }
    }
}

#[test]
fn slots_closed_unknown_and_unsupported_inputs_are_distinct() {
    let d = date("20260904");
    let mut c = MemoryCalendar::default();
    c.put(entry("kr", "krx", d, CalendarState::ConfirmedClosed));
    let e = engine(c);
    assert!(matches!(
        e.expected_slots("J", d, "1m").unwrap(),
        SlotOutcome::KnownClosed { .. }
    ));
    assert!(matches!(
        e.expected_slots("NX", d, "1m").unwrap(),
        SlotOutcome::Unavailable { .. }
    ));
    assert!(
        matches!(e.expected_slots("UN",d,"1m").unwrap(),SlotOutcome::Unavailable {reason,..} if reason=="unified_calendar_incomplete")
    );
    // SPLIT-P3B admits 60m while retaining closed/unknown calendar states.
    assert!(matches!(
        e.expected_slots("J", d, "60m").unwrap(),
        SlotOutcome::KnownClosed { .. }
    ));
    for interval in ["D", "W", "M", "Y", "90m", "0m", "2m"] {
        assert!(e.expected_slots("J", d, interval).is_err());
    }
    assert!(e.expected_slots("bad", d, "1m").is_err());
    let mut c = MemoryCalendar::default();
    c.put(entry("kr", "krx", d, CalendarState::ConfirmedOpen));
    assert!(
        matches!(engine(c).expected_slots("J",d,"1m").unwrap(),SlotOutcome::Unavailable {reason,..} if reason=="boundary_history_unverified")
    );
}

#[test]
fn slots_us_early_close_and_nxt_official_delayed_open() {
    let d = date("20261127");
    let mut c = normal_calendar(d);
    let mut us = ordinary("us", "regular", d);
    let mut windows = us.boundary_overrides.take().unwrap().windows;
    windows
        .iter_mut()
        .find(|w| w.window_code == "regular")
        .unwrap()
        .end = "13:00:00".into();
    windows
        .iter_mut()
        .find(|w| w.window_code == "after")
        .unwrap()
        .start = "13:00:00".into();
    windows
        .iter_mut()
        .find(|w| w.window_code == "after")
        .unwrap()
        .end = "17:00:00".into();
    c.put(override_windows(us, windows));
    assert_eq!(
        slots(engine(c).expected_slots("regular", d, "1m").unwrap()).len(),
        210
    );
    let fixtures: Vec<MarketCalendarEntry> = serde_json::from_str(include_str!(
        "../../../contracts/fixtures/nxt-calendar/boundary-fixtures.json"
    ))
    .unwrap();
    for entry in fixtures {
        let d = date(&entry.date);
        let mut c = MemoryCalendar::default();
        c.put(entry);
        let got = slots(engine(c).expected_slots("NX", d, "1m").unwrap());
        assert_eq!(got[0].ts, local_epoch(d, 10 * 3600, Seoul).unwrap());
        assert!(!got
            .iter()
            .any(|s| s.ts == local_epoch(d, 8 * 3600, Seoul).unwrap()));
    }
}

#[test]
fn retained_ls_fixtures_hashes_counts_auction_merges_and_short_bar() {
    let dir = crate::calendar_contract::contract_dir();
    let f: Value =
        serde_json::from_slice(&fs::read(dir.join("candle-slot-fixtures.json")).unwrap()).unwrap();
    let mut rows = BTreeMap::new();
    for p in f["probes"].as_array().unwrap() {
        let raw = fs::read(dir.join(p["response_ref"].as_str().unwrap())).unwrap();
        assert_eq!(hash(&raw), p["response_hash"]);
        let payload: Value = serde_json::from_slice(&raw).unwrap();
        let data = payload["payload"]["t8452OutBlock1"]
            .as_array()
            .unwrap()
            .clone();
        assert_eq!(data.len() as u64, p["row_count"].as_u64().unwrap());
        rows.insert(p["ncnt"].as_u64().unwrap(), data);
    }
    assert_eq!(rows[&60].len(), 7);
    for check in f["ohlcv_crosschecks"].as_array().unwrap() {
        let selected: Vec<_> = rows[&1]
            .iter()
            .filter(|r| {
                check["one_minute_source_labels"]
                    .as_array()
                    .unwrap()
                    .contains(&r["time"])
            })
            .collect();
        let volume: i64 = selected
            .iter()
            .map(|r| r["jdiff_vol"].as_i64().unwrap())
            .sum();
        let observed = rows[&check["ncnt"].as_u64().unwrap()]
            .iter()
            .find(|r| r["time"] == check["provider_label"])
            .unwrap();
        assert_eq!(volume, observed["jdiff_vol"].as_i64().unwrap());
        assert_eq!(selected[0]["open"], observed["open"]);
        assert_eq!(selected.last().unwrap()["close"], observed["close"]);
        assert_eq!(
            selected
                .iter()
                .map(|r| r["high"].as_i64().unwrap())
                .max()
                .unwrap(),
            observed["high"].as_i64().unwrap()
        );
        assert_eq!(
            selected
                .iter()
                .map(|r| r["low"].as_i64().unwrap())
                .min()
                .unwrap(),
            observed["low"].as_i64().unwrap()
        );
    }
}

pub(crate) fn period_calendar(start: &str, end: &str) -> MemoryCalendar {
    use chrono::Datelike;
    let mut c = MemoryCalendar::default();
    let mut d = date(start);
    while d <= date(end) {
        for (market, venue) in [("kr", "krx"), ("kr", "nxt"), ("us", "regular")] {
            let state = if d.weekday().num_days_from_monday() >= 5 {
                CalendarState::ConfirmedClosed
            } else {
                CalendarState::ConfirmedOpen
            };
            c.put(entry(market, venue, d, state));
        }
        d = d.succ_opt().unwrap();
    }
    c
}
fn range(start: &str, end: &str, now: &str) -> DateRange {
    DateRange {
        start: date(start),
        end: date(end),
        as_of: instant(now),
    }
}
fn periods(outcome: PeriodOutcome) -> Vec<PeriodKey> {
    match outcome {
        PeriodOutcome::Available { periods, .. } => periods,
        _ => panic!("{outcome:?}"),
    }
}

#[test]
fn nxt_launch_periods_clip_observation_without_changing_keys() {
    let c = period_calendar("20250304", "20251231");
    for (tf, start, end, last, label) in [
        ("W", "20250303", "20250309", "20250307", "2025-W10"),
        ("M", "20250301", "20250331", "20250331", "2025-03"),
        ("Y", "20250101", "20251231", "20251231", "2025"),
    ] {
        let r = range(start, end, "2026-01-01T12:00:00+09:00");
        let outcome = engine(c.clone())
            .expected_periods("NX", "nxt", tf, r)
            .unwrap();
        let ps = periods(outcome);
        assert_eq!(ps.len(), 1);
        let p = &ps[0];
        assert_eq!(p.first_trading_date, date("20250304"));
        assert_eq!(p.last_trading_date, date(last));
        assert_eq!(p.label, label);
        assert_eq!(
            p.physical_ts,
            date(last)
                .and_hms_opt(0, 0, 0)
                .unwrap()
                .and_utc()
                .timestamp()
        );
        assert_eq!(p.state, PeriodState::Closed);
        // A missing date AFTER launch must still invalidate the period.
        let mut hole = c.clone();
        hole.0
            .remove(&("kr".into(), "nxt".into(), date("20250305")));
        assert!(matches!(
            engine(hole).expected_periods("NX", "nxt", tf, r).unwrap(),
            PeriodOutcome::Unavailable { reason, .. } if reason == "calendar_incomplete"
        ));
    }
}

#[test]
fn nxt_launch_does_not_clip_prelaunch_or_other_sessions() {
    let c = period_calendar("20250304", "20250309");
    for (session, venue, tf, start, end) in [
        ("NX", "nxt", "D", "20250303", "20250303"),
        ("NX", "nxt", "W", "20250224", "20250302"),
        ("NX", "nxt", "M", "20250201", "20250228"),
        ("J", "krx", "W", "20250303", "20250309"),
        ("UN", "unified", "W", "20250303", "20250309"),
        ("regular", "regular", "W", "20250303", "20250309"),
    ] {
        let r = range(start, end, "2025-04-01T12:00:00+09:00");
        let expected = if session == "UN" {
            "unified_calendar_incomplete"
        } else {
            "calendar_incomplete"
        };
        assert!(
            matches!(
                engine(c.clone()).expected_periods(session, venue, tf, r).unwrap(),
                PeriodOutcome::Unavailable { reason, .. } if reason == expected
            ),
            "{session}/{tf}"
        );
    }
}

#[test]
fn periods_past_hole_precedes_forming_and_requested_slice_cannot_hide_it() {
    for missing in [true, false] {
        let mut c = period_calendar("20260831", "20260906");
        let key = ("kr".into(), "krx".into(), date("20260901"));
        if missing {
            c.0.remove(&key);
        } else {
            c.0.get_mut(&key).unwrap().state = CalendarState::Unverified;
        }
        let got = engine(c)
            .expected_periods(
                "J",
                "krx",
                "W",
                range("20260903", "20260904", "2026-09-10T12:00:00+09:00"),
            )
            .unwrap();
        assert!(
            matches!(got,PeriodOutcome::Unavailable {reason,..} if reason=="calendar_incomplete")
        );
    }
}

#[test]
fn periods_current_week_forming_closed_week_and_utc_physical_key() {
    let c = period_calendar("20260831", "20260906");
    let e = engine(c);
    let forming = periods(
        e.expected_periods(
            "J",
            "krx",
            "W",
            range("20260902", "20260902", "2026-09-02T23:00:00+09:00"),
        )
        .unwrap(),
    );
    assert_eq!(forming[0].state, PeriodState::Forming);
    assert_eq!(forming[0].physical_ts, epoch("2026-09-02T00:00:00Z"));
    assert_eq!(forming[0].label, "2026-W36");
    let closed = periods(
        e.expected_periods(
            "J",
            "krx",
            "W",
            range("20260904", "20260904", "2026-09-05T12:00:00+09:00"),
        )
        .unwrap(),
    );
    assert_eq!(closed[0].state, PeriodState::Closed);
    assert_eq!(closed[0].physical_ts, epoch("2026-09-04T00:00:00Z"));
    assert_eq!(closed[0].first_trading_date, date("20260831"));
}

#[test]
fn periods_all_closed_week_produces_no_key_and_unstarted_future_is_not_closed() {
    let mut c = period_calendar("20260216", "20260222");
    for e in c.0.values_mut() {
        e.state = CalendarState::ConfirmedClosed;
    }
    assert!(matches!(
        engine(c)
            .expected_periods(
                "J",
                "krx",
                "W",
                range("20260216", "20260222", "2026-02-23T12:00:00+09:00")
            )
            .unwrap(),
        PeriodOutcome::KnownClosed { .. }
    ));
    assert!(
        matches!(engine(MemoryCalendar::default()).expected_periods("J","krx","W",range("20260907","20260911","2026-09-05T12:00:00+09:00")).unwrap(),PeriodOutcome::Unavailable {reason,..} if reason=="period_not_started")
    );
}

#[test]
fn periods_month_year_are_forming_after_latest_friday_and_past_month_closes() {
    let e = engine(period_calendar("20260101", "20260906"));
    for tf in ["M", "Y"] {
        let result = periods(
            e.expected_periods(
                "J",
                "krx",
                tf,
                range("20260904", "20260904", "2026-09-05T12:00:00+09:00"),
            )
            .unwrap(),
        );
        assert_eq!(result[0].state, PeriodState::Forming, "{tf}");
        assert_eq!(result[0].last_trading_date, date("20260904"));
    }
    let result = periods(
        e.expected_periods(
            "J",
            "krx",
            "M",
            range("20260810", "20260820", "2026-09-05T12:00:00+09:00"),
        )
        .unwrap(),
    );
    assert_eq!(result[0].state, PeriodState::Closed);
    assert_eq!(result[0].physical_ts, epoch("2026-08-31T00:00:00Z"));
}

#[test]
fn periods_daily_settlement_is_date_specific_and_un_uses_only_open_components() {
    let d = date("20260904");
    let mut c = normal_calendar(d);
    c.put(entry("kr", "nxt", d, CalendarState::ConfirmedClosed));
    let mut krx = ordinary("kr", "krx", d);
    let mut windows = krx.boundary_overrides.take().unwrap().windows;
    windows
        .iter_mut()
        .find(|w| w.window_code == "regular")
        .unwrap()
        .end = "12:50:00".into();
    let close = windows
        .iter_mut()
        .find(|w| w.window_code == "closing_auction")
        .unwrap();
    close.start = "12:50:00".into();
    close.end = "13:00:00".into();
    c.put(override_windows(krx, windows));
    let e = engine(c);
    let (h, m) = crate::candle_time::venue_settle_hhmm("krx");
    let settle = i64::from(h) * 3600 + i64::from(m) * 60;
    let lag = (settle - (15 * 3600 + 30 * 60)).max(0);
    // KRX D volume includes the after-market: an early regular close shifts
    // the lag but never settles before that date's KRX settle time.
    let expected =
        (epoch("2026-09-04T13:00:00+09:00") + lag).max(epoch("2026-09-04T00:00:00+09:00") + settle);
    assert_eq!(expected, epoch("2026-09-04T20:10:00+09:00"));
    let mut r = range("20260904", "20260904", "2026-09-04T12:00:00+09:00");
    r.as_of = DateTime::from_timestamp(expected - 1, 0).unwrap();
    assert_eq!(
        periods(e.expected_periods("UN", "unified", "D", r).unwrap())[0].state,
        PeriodState::Forming
    );
    r.as_of = DateTime::from_timestamp(expected, 0).unwrap();
    let got = e.expected_periods("UN", "unified", "D", r).unwrap();
    if let PeriodOutcome::Available {
        periods,
        calendar_proof,
    } = got
    {
        assert_eq!(periods[0].state, PeriodState::Closed);
        assert_eq!(periods[0].settlement_at, expected);
        assert_eq!(calendar_proof.dates.len(), 2);
        assert!(calendar_proof
            .dates
            .iter()
            .any(|p| p.boundary_proof_id.is_some()));
    } else {
        panic!("expected available");
    }
}

#[test]
fn krx_daily_includes_after_market_and_settles_after_20_10() {
    // 2026-10-22: KRX D price is regular, volume includes the 16:00~20:00 after-market.
    let d = date("20260903");
    let e = engine(normal_calendar(d));
    let at = |venue: &str, session: &str, now: &str| {
        periods(
            e.expected_periods(session, venue, "D", range("20260903", "20260903", now))
                .unwrap(),
        )
        .remove(0)
    };
    for now in ["16:09", "16:11", "20:09"] {
        let p = at("krx", "J", &format!("2026-09-03T{now}:00+09:00"));
        assert_eq!(p.state, PeriodState::Forming, "{now}");
        assert_eq!(p.forming_reason, Some(FormingReason::SettlementPending));
    }
    let p = at("krx", "J", "2026-09-03T20:11:00+09:00");
    assert_eq!(p.state, PeriodState::Closed);
    assert_eq!(p.settlement_at, epoch("2026-09-03T20:10:00+09:00"));
    // NXT and the unified axis keep the later NXT settle time.
    for (venue, session) in [("nxt", "NX"), ("unified", "UN")] {
        let p = at(venue, session, "2026-09-03T20:11:00+09:00");
        assert_eq!(p.state, PeriodState::Forming, "{venue}");
        assert_eq!(
            p.settlement_at,
            epoch("2026-09-03T20:30:00+09:00"),
            "{venue}"
        );
    }
    // A holiday has no KRX D to settle.
    let mut c = normal_calendar(d);
    c.put(entry("kr", "krx", d, CalendarState::ConfirmedClosed));
    assert!(matches!(
        engine(c)
            .expected_periods(
                "J",
                "krx",
                "D",
                range("20260903", "20260903", "2026-09-03T20:11:00+09:00")
            )
            .unwrap(),
        PeriodOutcome::KnownClosed { .. }
    ));
}

#[test]
fn kr_index_settles_on_its_own_clock_and_equity_floor_holds() {
    let d = date("20260903");
    let e = engine(normal_calendar(d));
    let r = |now: &str| range("20260903", "20260903", now);
    let index = |now: &str| periods(e.expected_kr_index_periods("D", r(now)).unwrap()).remove(0);
    assert_eq!(
        index("2026-09-03T16:09:00+09:00").state,
        PeriodState::Forming
    );
    let p = index("2026-09-03T16:10:00+09:00");
    assert_eq!(p.state, PeriodState::Closed);
    assert_eq!(p.settlement_at, epoch("2026-09-03T16:10:00+09:00"));
    let equity = periods(
        e.expected_periods("J", "krx", "D", r("2026-09-03T16:10:00+09:00"))
            .unwrap(),
    );
    assert_eq!(equity[0].state, PeriodState::Forming);
    // An old 16:10 setting cannot pull the equity settlement before 20:10.
    static KRX_UPDATE_ENV: std::sync::Mutex<()> = std::sync::Mutex::new(());
    let _lock = KRX_UPDATE_ENV.lock().unwrap_or_else(|err| err.into_inner());
    struct RestoreKrxUpdate(Option<std::ffi::OsString>);
    impl Drop for RestoreKrxUpdate {
        fn drop(&mut self) {
            match &self.0 {
                Some(value) => std::env::set_var("CANDLE_UPDATE_AT_KRX", value),
                None => std::env::remove_var("CANDLE_UPDATE_AT_KRX"),
            }
        }
    }
    let _restore = RestoreKrxUpdate(std::env::var_os("CANDLE_UPDATE_AT_KRX"));
    std::env::set_var("CANDLE_UPDATE_AT_KRX", "16:10");
    assert_eq!(crate::candle_time::venue_settle_hhmm("krx"), (20, 10));
}

#[test]
fn periods_venue_isolation_us_regular_equivalence_and_prelaunch_un() {
    let d = date("20260904");
    let mut c = normal_calendar(d);
    c.put(entry("kr", "nxt", d, CalendarState::ConfirmedClosed));
    let e = engine(c);
    let r = range("20260904", "20260904", "2026-09-05T12:00:00+09:00");
    assert_eq!(
        periods(e.expected_periods("J", "krx", "D", r).unwrap()).len(),
        1
    );
    assert!(matches!(
        e.expected_periods("NX", "nxt", "D", r).unwrap(),
        PeriodOutcome::KnownClosed { .. }
    ));
    let reference = e.expected_periods("regular", "regular", "D", r).unwrap();
    for session in ["daytime", "premarket", "after"] {
        assert_eq!(
            e.expected_periods(session, "regular", "D", r).unwrap(),
            reference
        );
    }
    let mut c = MemoryCalendar::default();
    c.put(entry(
        "kr",
        "krx",
        date("20250303"),
        CalendarState::ConfirmedOpen,
    ));
    assert_eq!(
        periods(
            engine(c)
                .expected_periods(
                    "UN",
                    "unified",
                    "D",
                    range("20250303", "20250303", "2025-03-04T12:00:00+09:00")
                )
                .unwrap()
        )
        .len(),
        1
    );
    for tf in ["60m", "1m", "d", ""] {
        assert!(e.expected_periods("J", "krx", tf, r).is_err());
    }
    assert!(e.expected_periods("NX", "krx", "D", r).is_err());
    assert!(e.expected_periods("daytime", "nxt", "D", r).is_err());
}

#[test]
fn periods_un_missing_axis_is_unavailable_and_future_missing_is_forming() {
    let mut c = period_calendar("20260831", "20260906");
    c.0.remove(&("kr".into(), "nxt".into(), date("20260902")));
    let got = engine(c)
        .expected_periods(
            "UN",
            "unified",
            "W",
            range("20260904", "20260904", "2026-09-05T12:00:00+09:00"),
        )
        .unwrap();
    assert!(
        matches!(got,PeriodOutcome::Unavailable {reason,..} if reason=="unified_calendar_incomplete")
    );
    let got = engine(period_calendar("20260831", "20260902"))
        .expected_periods(
            "J",
            "krx",
            "W",
            range("20260902", "20260902", "2026-09-02T12:00:00+09:00"),
        )
        .unwrap();
    assert_eq!(periods(got)[0].state, PeriodState::Forming);
}

#[test]
fn forming_reasons_preserve_state_and_distinguish_future_calendar_holes() {
    let c = period_calendar("20260831", "20260906");
    let r = range("20260903", "20260903", "2026-09-03T21:00:00+09:00");
    let p = periods(
        engine(c.clone())
            .expected_periods("J", "krx", "W", r)
            .unwrap(),
    )
    .remove(0);
    assert_eq!(p.state, PeriodState::Forming);
    assert_eq!(p.forming_reason, Some(FormingReason::NotYetEnded));
    let mut unknown = c.clone();
    unknown
        .0
        .remove(&("kr".into(), "krx".into(), date("20260904")));
    let p = periods(
        engine(unknown)
            .expected_periods("J", "krx", "W", r)
            .unwrap(),
    )
    .remove(0);
    assert_eq!(p.state, PeriodState::Forming);
    assert_eq!(
        p.forming_reason,
        Some(FormingReason::RemainingDatesUnverified {
            count: 1,
            first: date("20260904"),
        })
    );
    let p = periods(
        engine(c)
            .expected_periods(
                "J",
                "krx",
                "D",
                range("20260903", "20260903", "2026-09-03T16:09:00+09:00"),
            )
            .unwrap(),
    )
    .remove(0);
    assert_eq!(p.state, PeriodState::Forming);
    assert_eq!(p.forming_reason, Some(FormingReason::SettlementPending));
}

#[test]
fn periods_iso_year_holiday_week_and_month_end_keys() {
    let mut c = period_calendar("20251229", "20260104");
    for d in ["20251231", "20260101"] {
        c.0.get_mut(&("kr".into(), "krx".into(), date(d)))
            .unwrap()
            .state = CalendarState::ConfirmedClosed;
    }
    let p = periods(
        engine(c)
            .expected_periods(
                "J",
                "krx",
                "W",
                range("20251230", "20260102", "2026-01-05T12:00:00+09:00"),
            )
            .unwrap(),
    );
    assert_eq!(p[0].label, "2026-W01");
    assert_eq!(p[0].first_trading_date, date("20251229"));
    assert_eq!(p[0].physical_ts, epoch("2026-01-02T00:00:00Z"));
    let mut c = period_calendar("20260801", "20260831");
    c.0.get_mut(&("kr".into(), "krx".into(), date("20260831")))
        .unwrap()
        .state = CalendarState::ConfirmedClosed;
    let p = periods(
        engine(c)
            .expected_periods(
                "J",
                "krx",
                "M",
                range("20260831", "20260831", "2026-09-01T12:00:00+09:00"),
            )
            .unwrap(),
    );
    assert_eq!(p[0].physical_ts, epoch("2026-08-28T00:00:00Z"));
}

#[test]
fn slot_contract_overlap_rejected_by_existing_n1_loader() {
    let source = crate::calendar_contract::contract_dir();
    let test_temp = crate::test_temp::TestTempDir::new("n2-overlap");
    let dir = test_temp.path().to_path_buf();
    for name in [
        "candle-slot-contract.json",
        "candle-slot-fixtures.json",
        "domestic-session-contract.json",
        "us-session-contract.json",
    ] {
        fs::copy(source.join(name), dir.join(name)).unwrap();
    }
    let mut v: Value =
        serde_json::from_slice(&fs::read(dir.join("candle-slot-contract.json")).unwrap()).unwrap();
    let mut duplicate = v["candle_slot_windows"]["krx"][2].clone();
    duplicate["code"] = Value::from("overlap");
    v["candle_slot_windows"]["krx"]
        .as_array_mut()
        .unwrap()
        .push(duplicate);
    fs::write(
        dir.join("candle-slot-contract.json"),
        serde_json::to_vec(&v).unwrap(),
    )
    .unwrap();
    assert!(ExpectationEngine::with_calendar(MemoryCalendar::default(), &dir, 60).is_err());
}

#[test]
fn slots_actual_dst_transition_has_seven_or_nine_hour_daytime() {
    // Injected open Sundays exercise the DST discontinuity itself, not just
    // adjacent weekdays. This is a test authority, not a production calendar.
    for (d, count) in [(date("20260308"), 420), (date("20261101"), 540)] {
        let got = slots(
            engine(normal_calendar(d))
                .expected_slots("daytime", d, "1m")
                .unwrap(),
        );
        assert_eq!(got.len(), count);
        assert!(got.windows(2).all(|pair| pair[1].ts - pair[0].ts == 60));
    }
    let start = epoch("2026-09-04T09:00:00+09:00");
    assert_eq!(
        boundary_fixed_start(epoch("2026-09-04T15:20:00+09:00"), "3m", start, None).unwrap(),
        epoch("2026-09-04T15:18:00+09:00")
    );
}

#[test]
fn timezone_signature() {
    let d = date("20260904");
    let e = engine(normal_calendar(d));
    let mut values = Vec::new();
    for session in ["J", "NX", "UN", "daytime", "premarket", "regular", "after"] {
        values.push(serde_json::to_value(e.expected_slots(session, d, "3m").unwrap()).unwrap());
    }
    let e = engine(period_calendar("20260831", "20260906"));
    for (session, venue) in [
        ("J", "krx"),
        ("NX", "nxt"),
        ("UN", "unified"),
        ("daytime", "regular"),
    ] {
        values.push(
            serde_json::to_value(
                e.expected_periods(
                    session,
                    venue,
                    "W",
                    range("20260904", "20260904", "2026-09-05T12:00:00Z"),
                )
                .unwrap(),
            )
            .unwrap(),
        );
    }
    println!(
        "N2_TZ_SIGNATURE={}",
        hash(&serde_json::to_vec(&values).unwrap())
    );
}

#[test]
fn slots_authoritative_omitted_session_is_closed_and_override_does_not_inherit_merge() {
    let d = date("20260904");
    let mut c = normal_calendar(d);
    let us = ordinary("us", "regular", d);
    let only_regular = us
        .boundary_overrides
        .as_ref()
        .unwrap()
        .windows
        .iter()
        .filter(|w| w.window_code == "regular")
        .cloned()
        .collect();
    c.put(override_windows(us, only_regular));
    let mut krx = ordinary("kr", "krx", d);
    let mut windows = krx.boundary_overrides.take().unwrap().windows;
    windows
        .iter_mut()
        .find(|w| w.window_code == "regular")
        .unwrap()
        .end = "12:50:00".into();
    let print = windows
        .iter_mut()
        .find(|w| w.window_code == "closing_auction")
        .unwrap();
    print.start = "12:50:00".into();
    print.end = "13:00:00".into();
    c.put(override_windows(krx, windows));
    let e = engine(c);
    assert!(matches!(
        e.expected_slots("after", d, "1m").unwrap(),
        SlotOutcome::KnownClosed { .. }
    ));
    let early = slots(e.expected_slots("J", d, "15m").unwrap());
    assert_eq!(
        early[early.len() - 2].partial_policy("LS"),
        PartialPolicy::Required
    );
    assert_eq!(early.last().unwrap().provenance.len(), 1);
}

#[test]
fn live_slots_share_official_grid_for_both_markets_and_us_dst() {
    for day in ["20260914", "20261105"] {
        let d = date(day);
        let mut calendar = MemoryCalendar::default();
        calendar.put(ordinary("kr", "krx", d));
        calendar.put(ordinary("kr", "nxt", d));
        calendar.put(ordinary("us", "regular", d));
        let e = engine(calendar);
        for session in ["J", "NX", "UN", "daytime", "premarket", "regular", "after"] {
            let live = e.expected_live_slots(session, d, "3m").unwrap();
            let SlotOutcome::Available { slots, .. } = e.expected_slots(session, d, "3m").unwrap()
            else {
                panic!("expected open {session}");
            };
            assert_eq!(live.calendar_state, "KnownOpen");
            assert_eq!(live.slots, slots);
            assert!(live.reason.is_none());
            assert!(live
                .execution_windows
                .iter()
                .all(|w| MarketSession::parse(session)
                    .unwrap()
                    .window_matches(&w.window_ref)));
            if session == "regular" {
                let offset = if day == "20260914" {
                    "-04:00"
                } else {
                    "-05:00"
                };
                let iso = d.format("%Y-%m-%d");
                assert_eq!(
                    live.start_ts,
                    Some(epoch(&format!("{iso}T09:30:00{offset}")))
                );
                assert_eq!(live.end_ts, Some(epoch(&format!("{iso}T16:00:00{offset}"))));
            }
        }
    }
}

#[test]
fn live_slots_keep_unknown_closed_projected_and_replacement_boundaries() {
    let d = date("20261127");
    let e = engine(MemoryCalendar::default());
    for session in ["UN", "regular"] {
        let live = e.expected_live_slots(session, d, "1m").unwrap();
        assert_eq!(live.calendar_state, "Unknown");
        assert!(live.slots.is_empty() && live.execution_windows.is_empty());
        assert!(live.start_ts.is_none() && live.end_ts.is_none());
    }
    for (market, venue, session) in [("kr", "nxt", "NX"), ("us", "regular", "regular")] {
        let mut calendar = MemoryCalendar::default();
        let mut closed = entry(market, venue, d, CalendarState::RuleProjectedClosed);
        closed.basis = "rule_projected".into();
        calendar.put(closed);
        let live = engine(calendar)
            .expected_live_slots(session, d, "1m")
            .unwrap();
        assert_eq!(live.calendar_state, "KnownClosed");
        assert_eq!(live.calendar_basis.as_deref(), Some("rule_projected"));
        assert!(live.slots.is_empty() && live.execution_windows.is_empty());
    }
    let mut calendar = MemoryCalendar::default();
    let early = override_windows(
        entry("us", "regular", d, CalendarState::RuleProjectedOpen),
        vec![BoundaryWindow {
            window_code: "regular".into(),
            start: "09:30:00".into(),
            end: "13:00:00".into(),
        }],
    );
    let mut early = early;
    early.basis = "rule_projected".into();
    calendar.put(early);
    let e = engine(calendar);
    let live = e.expected_live_slots("regular", d, "1m").unwrap();
    assert_eq!(live.calendar_basis.as_deref(), Some("rule_projected"));
    assert_eq!(live.slots.len(), 210);
    assert_eq!(live.end_ts, Some(epoch("2026-11-27T13:00:00-05:00")));
    assert_eq!(
        e.expected_live_slots("after", d, "1m")
            .unwrap()
            .calendar_state,
        "KnownClosed"
    );
}
