//! LIVE4-KC: KIS equity prices can change until the next official trading day.
//! No minute-price replacement; index/NX/UN settlement contracts are unchanged.
use super::*;
use crate::candle_expectations::PeriodKey;

pub(super) fn applies(key: &Key) -> bool {
    key.market == "kr"
        && key.axis == "J"
        && !key.index()
        && matches!(key.timeframe.as_str(), "D" | "W" | "M" | "Y")
}

/// Same period-end boundary as backtest candle_wal/krx_finality::archived.
/// Calendar coverage and the physical last-trade label do not change it.
pub(super) fn archived(timeframe: &str, date: NaiveDate) -> Result<bool> {
    let (_, end) = crate::candle_expectations::Timeframe::parse(timeframe)?.bounds(date)?;
    Ok(end < NaiveDate::from_ymd_opt(2026, 9, 14).unwrap())
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::candle_expectations::{
        tests::{engine, entry, MemoryCalendar},
        CalendarState,
    };
    use chrono::Datelike;

    #[test]
    fn live4_f1_archived_uses_period_end_not_last_trade_or_calendar_start() {
        for (tf, old, affected) in [
            ("D", "2015-12-30", "2026-09-14"),
            ("W", "2026-09-11", "2026-09-14"),
            ("M", "2026-08-31", "2026-09-11"),
            ("Y", "2015-12-30", "2026-09-11"),
        ] {
            assert!(archived(tf, old.parse().unwrap()).unwrap());
            assert!(!archived(tf, affected.parse().unwrap()).unwrap());
        }
        assert!(archived("D", "2026-09-13".parse().unwrap()).unwrap());
    }

    #[test]
    fn live4_next_trading_day_period_end_holiday_and_unknown() {
        let date = |s| NaiveDate::parse_from_str(s, "%Y%m%d").unwrap();
        let instant = |s: &str| s.parse::<DateTime<Utc>>().unwrap();
        let mut cal = MemoryCalendar::default();
        let mut day = date("20260101");
        while day <= date("20270105") {
            let closed = day.weekday().num_days_from_monday() >= 5
                || day == date("20270101")
                || (date("20260924")..=date("20260928")).contains(&day);
            cal.0.insert(
                ("kr".into(), "krx".into(), day),
                entry(
                    "kr",
                    "krx",
                    day,
                    if closed {
                        CalendarState::ConfirmedClosed
                    } else {
                        CalendarState::ConfirmedOpen
                    },
                ),
            );
            day = day.succ_opt().unwrap();
        }
        let check = |cal: MemoryCalendar, tf, day, at| {
            let e = engine(cal);
            let at = instant(at);
            let PeriodOutcome::Available { mut periods, .. } = e
                .expected_periods(
                    "J",
                    "krx",
                    tf,
                    DateRange {
                        start: date(day),
                        end: date(day),
                        as_of: at,
                    },
                )
                .unwrap()
            else {
                panic!("period")
            };
            apply(&e, &mut periods[0], at);
            periods[0].state
        };
        for (tf, day, early, ready) in [
            (
                "D",
                "20261023",
                "2026-10-25T11:10:00Z",
                "2026-10-26T11:10:00Z",
            ),
            (
                "W",
                "20260921",
                "2026-09-28T11:10:00Z",
                "2026-09-29T11:10:00Z",
            ),
            (
                "M",
                "20261001",
                "2026-11-02T11:09:59Z",
                "2026-11-02T11:10:00Z",
            ),
            (
                "Y",
                "20260101",
                "2027-01-03T11:10:00Z",
                "2027-01-04T11:10:00Z",
            ),
        ] {
            assert_eq!(
                check(cal.clone(), tf, day, early),
                PeriodState::Forming,
                "{tf}"
            );
            assert_eq!(
                check(cal.clone(), tf, day, ready),
                PeriodState::Closed,
                "{tf}"
            );
        }
        cal.0.remove(&("kr".into(), "krx".into(), date("20261024")));
        assert_eq!(
            check(cal, "D", "20261023", "2026-10-26T11:10:00Z"),
            PeriodState::Forming
        );
    }
}

pub(super) fn apply<C: Calendar>(
    engine: &ExpectationEngine<C>,
    period: &mut PeriodKey,
    observed: DateTime<Utc>,
) {
    if archived(match period.timeframe {
        crate::candle_expectations::Timeframe::D => "D",
        crate::candle_expectations::Timeframe::W => "W",
        crate::candle_expectations::Timeframe::M => "M",
        crate::candle_expectations::Timeframe::Y => "Y",
    }, period.last_trading_date).unwrap_or(false) {
        return;
    }
    // A still-open bucket has no final last trading day yet.
    if period.state != PeriodState::Closed {
        period.settlement_at = 0;
        return;
    }
    period.state = PeriodState::Forming;
    period.settlement_at = 0; // No old same-day deadline while next day is unknown.
    let Some(mut next) = period.last_trading_date.succ_opt() else {
        return;
    };
    let today = observed.with_timezone(&chrono_tz::Asia::Seoul).date_naive();
    while next <= today {
        match engine.expected_periods(
            "J",
            "krx",
            "D",
            DateRange {
                start: next,
                end: next,
                as_of: observed,
            },
        ) {
            Ok(PeriodOutcome::KnownClosed { .. }) => {
                let Some(day) = next.succ_opt() else {
                    return;
                };
                next = day;
            }
            Ok(PeriodOutcome::Available { .. }) => {
                period.settlement_at =
                    next.and_hms_opt(20, 10, 0).unwrap().and_utc().timestamp() - 9 * 3600;
                if observed.timestamp() >= period.settlement_at {
                    period.state = PeriodState::Closed;
                }
                return;
            }
            _ => return, // An unverified date is never skipped as a holiday.
        }
    }
}
