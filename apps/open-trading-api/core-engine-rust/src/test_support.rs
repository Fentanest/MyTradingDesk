//! Shared test-only guards, wait helpers, and time fixtures.
#![cfg(test)]

use std::ffi::{OsStr, OsString};
use std::time::Duration;

/// Restores process environment variables when dropped, including on panic.
pub(crate) struct EnvGuard {
    saved: Vec<(&'static str, Option<OsString>)>,
}

impl EnvGuard {
    fn empty() -> Self {
        Self { saved: Vec::new() }
    }

    fn remember(&mut self, key: &'static str) -> Option<OsString> {
        let previous = std::env::var_os(key);
        self.saved.push((key, previous.clone()));
        previous
    }

    pub(crate) fn set(key: &'static str, value: impl AsRef<OsStr>) -> Self {
        let mut guard = Self::empty();
        guard.remember(key);
        std::env::set_var(key, value);
        guard
    }

    pub(crate) fn remove(key: &'static str) -> Self {
        let mut guard = Self::empty();
        guard.remember(key);
        std::env::remove_var(key);
        guard
    }

    pub(crate) fn remove_many<const N: usize>(keys: [&'static str; N]) -> Self {
        let mut guard = Self::empty();
        for key in keys {
            guard.remember(key);
            std::env::remove_var(key);
        }
        guard
    }
}

impl Drop for EnvGuard {
    fn drop(&mut self) {
        for (key, previous) in self.saved.iter().rev() {
            if let Some(value) = previous {
                std::env::set_var(key, value);
            } else {
                std::env::remove_var(key);
            }
        }
    }
}

/// Poll `ready` until it returns true, failing the test after `timeout`.
pub(crate) async fn wait_until(timeout: Duration, mut ready: impl FnMut() -> bool) {
    tokio::time::timeout(timeout, async {
        while !ready() {
            tokio::time::sleep(Duration::from_millis(5)).await;
        }
    })
    .await
    .unwrap_or_else(|_| panic!("timed out after {timeout:?}"));
}

/// Normalize fields that still read the live wall clock in golden fixtures.
pub(crate) fn normalize_golden(value: &mut serde_json::Value) {
    match value {
        serde_json::Value::Object(map) => {
            for (key, child) in map.iter_mut() {
                match key.as_str() {
                    "observed_at" | "evaluated_at" if !child.is_null() => {
                        *child = serde_json::json!("<normalized>")
                    }
                    _ => normalize_golden(child),
                }
            }
        }
        serde_json::Value::Array(items) => items.iter_mut().for_each(normalize_golden),
        _ => {}
    }
}

pub(crate) fn golden_path(root: &str, name: &str) -> std::path::PathBuf {
    std::path::Path::new(env!("CARGO_MANIFEST_DIR"))
        .join(root)
        .join("tests/golden")
        .join(format!("{name}.json"))
}


/// Attach a synthetic boundary override proof to a market-calendar entry.
pub(crate) fn override_entry_for<I>(
    mut entry: crate::calendar_types::MarketCalendarEntry<I>,
    market: &str,
    timezone: &str,
    windows: &[(&str, &str, &str)],
) -> crate::calendar_types::MarketCalendarEntry<I> {
    use crate::calendar_contract::{boundary_proof_id, BoundaryOverrides, BoundaryWindow, Contract};
    let venue = entry.venue.clone();
    let mut overrides = BoundaryOverrides {
        suppressed_windows: vec![],
        timezone: timezone.into(),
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
        market,
        &venue,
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

pub(crate) mod time {
    use chrono::{DateTime, NaiveDate, NaiveDateTime, Utc};

    pub(crate) const DAY: i64 = 86_400;

    pub(crate) fn naive(
        year: i32,
        month: u32,
        day: u32,
        hour: u32,
        minute: u32,
        second: u32,
    ) -> NaiveDateTime {
        NaiveDate::from_ymd_opt(year, month, day)
            .and_then(|date| date.and_hms_opt(hour, minute, second))
            .expect("valid wall clock")
    }

    /// Parse either `YYYY-MM-DD` or compact `YYYYMMDD`.
    pub(crate) fn date(raw: &str) -> NaiveDate {
        let format = if raw.contains('-') { "%Y-%m-%d" } else { "%Y%m%d" };
        NaiveDate::parse_from_str(raw, format)
            .unwrap_or_else(|error| panic!("invalid date {raw:?}: {error}"))
    }

    pub(crate) fn instant(raw: &str) -> DateTime<Utc> {
        DateTime::parse_from_rfc3339(raw)
            .unwrap_or_else(|error| panic!("invalid RFC3339 instant {raw:?}: {error}"))
            .with_timezone(&Utc)
    }

    pub(crate) fn utc(raw: &str) -> DateTime<Utc> {
        instant(raw)
    }

    pub(crate) fn epoch(raw: &str) -> i64 {
        instant(raw).timestamp()
    }

    pub(crate) fn day_ts(raw: &str) -> i64 {
        date(raw)
            .and_hms_opt(0, 0, 0)
            .expect("midnight")
            .and_utc()
            .timestamp()
    }

    #[allow(dead_code)] // shared parity helper; WTS date fixtures use string keys
    pub(crate) fn day_ts_ymd(year: i32, month: u32, day: u32) -> i64 {
        naive(year, month, day, 0, 0, 0).and_utc().timestamp()
    }

    pub(crate) fn utc_ts(
        year: i32,
        month: u32,
        day: u32,
        hour: u32,
        minute: u32,
    ) -> i64 {
        naive(year, month, day, hour, minute, 0)
            .and_utc()
            .timestamp()
    }

    /// KST wall-clock tuple (same calendar fields as the Korean market).
    pub(crate) fn kst(
        year: i32,
        month: u32,
        day: u32,
        hour: u32,
        minute: u32,
    ) -> NaiveDateTime {
        naive(year, month, day, hour, minute, 0)
    }

    pub(crate) fn minute_ts(
        year: i32,
        month: u32,
        day: u32,
        hour: u32,
        minute: u32,
    ) -> i64 {
        crate::candle_time::kst_naive_to_epoch(kst(year, month, day, hour, minute))
    }

    /// KST instant from compact date (`YYYYMMDD`) and `HHMM`/`HHMMSS`.
    pub(crate) fn kst_ts(date_text: &str, time_text: &str) -> i64 {
        let date = date(date_text);
        let digits = time_text.as_bytes();
        let hour: u32 = time_text[0..2].parse().expect("hour");
        let minute: u32 = time_text[2..4].parse().expect("minute");
        let second: u32 = if digits.len() == 6 {
            time_text[4..6].parse().expect("second")
        } else {
            assert_eq!(digits.len(), 4, "time must be HHMM or HHMMSS: {time_text:?}");
            0
        };
        crate::candle_time::kst_naive_to_epoch(
            date.and_hms_opt(hour, minute, second)
                .expect("valid KST wall clock"),
        )
    }

    pub(crate) fn et_naive(
        year: i32,
        month: u32,
        day: u32,
        hour: u32,
        minute: u32,
        second: u32,
    ) -> NaiveDateTime {
        naive(year, month, day, hour, minute, second)
    }

    pub(crate) fn et_ymd(
        year: i32,
        month: u32,
        day: u32,
        hour: u32,
        minute: u32,
        second: u32,
    ) -> i64 {
        crate::us_session::local_naive_to_epoch(naive(
            year, month, day, hour, minute, second,
        ))
    }

    /// US Eastern wall clock from `YYYY-MM-DD` and explicit time fields.
    pub(crate) fn et_ts(date_text: &str, hour: u32, minute: u32, second: u32) -> i64 {
        crate::us_session::local_naive_to_epoch(
            date(date_text)
                .and_hms_opt(hour, minute, second)
                .expect("valid US wall clock"),
        )
    }
}
