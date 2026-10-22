//! Nonpersistent query admission and exact ET weekend windows.
use anyhow::{bail, Result};
use chrono::{Datelike, Duration, TimeZone, Utc, Weekday};
use chrono_tz::America::New_York;

const WINDOW_SECONDS: i64 = 18_000;

#[derive(Clone, Debug, PartialEq, Eq)]
struct QueryPeriodKey {
    market: String,
    venue: String,
    symbol: String,
    period: String,
    bucket_id: String,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(crate) struct ExecutionWindow {
    pub start_utc: i64,
    pub end_utc: i64,
}

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub(crate) struct WeekendTransportCapability {
    pub signed_start_end_window: bool,
}

/// Exact domestic equity axes used by the updater, N1 fetcher and DQ reader.
/// Unified and overseas/index axes keep the original N14-D transport contract.
pub(crate) fn domestic_daily_period(market: &str, venue: &str, period: &str) -> bool {
    matches!(period, "W" | "M" | "Y")
        && ((market == "kr" && matches!(venue, "krx" | "nxt" | "K" | "N"))
            || (matches!(market, "krx" | "nxt") && venue == market))
}

/// CAL-0i: US equity aliases used by canonical storage, updater and N1 readers.
/// US index (t3518) periods follow the same rule since 2026-10-22.
pub(crate) fn us_daily_period(market: &str, venue: &str, period: &str) -> bool {
    market == "us"
        && matches!(
            venue,
            "regular" | "us" | "NAS" | "NYS" | "AMS" | "81" | "82" | "index"
        )
        && matches!(period, "W" | "M" | "Y")
}

/// Read-only probes need the same signed transport window without consuming a
/// durable ingestion coordinate. Keeping the requested venue on this key makes
/// K/N/U query identity auditable while leaving load completion to store writers.
#[derive(Clone, Debug, PartialEq, Eq)]
pub(crate) struct QueryPeriodAdmission {
    key: QueryPeriodKey,
    pub window: ExecutionWindow,
}

impl QueryPeriodAdmission {
    pub(crate) fn transport_window(&self) -> crate::ls_coordinator::ExecutionWindow {
        crate::ls_coordinator::ExecutionWindow {
            start_utc: self.window.start_utc,
            end_utc: self.window.end_utc,
        }
    }
}

/// KRX, NXT and unified queries are distinct transport coordinates.
#[allow(clippy::too_many_arguments)]
pub(crate) fn admit_query_period_at(
    market: &str,
    venue: &str,
    symbol: &str,
    period: &str,
    bucket_id: &str,
    capability: WeekendTransportCapability,
    now_utc: i64,
) -> Result<Option<QueryPeriodAdmission>> {
    if !matches!(period, "W" | "M" | "Y")
        || domestic_daily_period(market, venue, period)
        || us_daily_period(market, venue, period)
    {
        return Ok(None);
    }
    if !capability.signed_start_end_window {
        let eta = next_window(now_utc).map(|window| window.start_utc);
        bail!(
            "queued_outside_window reason=blocked_transport_window_capability_unavailable eta={eta:?}"
        )
    }
    let Some(window) = containing_window(now_utc) else {
        let eta = next_window(now_utc).map(|window| window.start_utc);
        bail!("queued_outside_window reason=outside_weekend_window eta={eta:?}")
    };
    Ok(Some(QueryPeriodAdmission {
        key: QueryPeriodKey {
            market: market.to_string(),
            venue: venue.to_string(),
            symbol: symbol.to_string(),
            period: period.to_string(),
            bucket_id: bucket_id.to_string(),
        },
        window,
    }))
}
pub(crate) fn window_for_local_date(date: chrono::NaiveDate) -> Option<ExecutionWindow> {
    if !matches!(date.weekday(), Weekday::Fri | Weekday::Sat) {
        return None;
    }
    let start = New_York
        .with_ymd_and_hms(date.year(), date.month(), date.day(), 20, 10, 0)
        .single()?
        .with_timezone(&Utc)
        .timestamp();
    Some(ExecutionWindow {
        start_utc: start,
        end_utc: start + WINDOW_SECONDS,
    })
}

pub(crate) fn containing_window(now_utc: i64) -> Option<ExecutionWindow> {
    let now = Utc.timestamp_opt(now_utc, 0).single()?;
    let local_date = now.with_timezone(&New_York).date_naive();
    for offset in [-1_i64, 0] {
        let date = local_date.checked_add_signed(Duration::days(offset))?;
        if let Some(window) = window_for_local_date(date) {
            if now_utc >= window.start_utc && now_utc < window.end_utc {
                return Some(window);
            }
        }
    }
    None
}

pub(crate) fn next_window(now_utc: i64) -> Option<ExecutionWindow> {
    let now = Utc.timestamp_opt(now_utc, 0).single()?;
    let local_date = now.with_timezone(&New_York).date_naive();
    (0..=8)
        .filter_map(|offset| window_for_local_date(local_date + Duration::days(offset)))
        .find(|window| window.end_utc > now_utc)
}

#[cfg(test)]
mod tests {
    use super::*;
    use chrono::NaiveDate;
    #[test]
    fn n14_d_window_boundaries_and_dst_fixtures_are_exact() {
        for (year, month, day) in [(2026, 3, 6), (2026, 3, 7), (2026, 10, 30), (2026, 10, 31)] {
            let date = chrono::NaiveDate::from_ymd_opt(year, month, day).unwrap();
            let window = window_for_local_date(date).unwrap();
            assert_eq!(window.end_utc - window.start_utc, 18_000);
            assert!(containing_window(window.start_utc - 1).is_none());
            assert_eq!(containing_window(window.start_utc), Some(window));
            assert!(containing_window(window.end_utc - 1).is_some());
            assert!(containing_window(window.end_utc).is_none());
        }
    }
    #[test]
    fn n14_d_cal0i_query_admission_exempts_only_equity_axes() {
        let inside = window_for_local_date(NaiveDate::from_ymd_opt(2026, 9, 4).unwrap())
            .unwrap()
            .start_utc;
        let capability = WeekendTransportCapability {
            signed_start_end_window: true,
        };
        for venue in ["K", "N"] {
            for at in [inside - 1, inside] {
                assert!(admit_query_period_at(
                    "kr", venue, "012170", "W", "2026-W36", capability, at
                )
                .unwrap()
                .is_none());
            }
        }
        let unified =
            admit_query_period_at("kr", "U", "012170", "W", "2026-W36", capability, inside)
                .unwrap()
                .unwrap();
        assert_eq!(unified.key.venue, "U");
        assert!(admit_query_period_at(
            "kr",
            "U",
            "012170",
            "W",
            "2026-W36",
            capability,
            inside - 1
        )
        .is_err());
        for (venue, symbol) in [("regular", "AAPL"), ("index", "SPX")] {
            assert!(admit_query_period_at(
                "us",
                venue,
                symbol,
                "W",
                "2026-W36",
                capability,
                inside - 1
            )
            .unwrap()
            .is_none());
        }
    }
}
