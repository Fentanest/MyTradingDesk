//! N7-F freshness consumes N2 expectations, never a second market calendar.
//! Historical minute reads end before the current session's live leg; the
//! merged series must independently reach the latest settled slot. Requiring
//! today's feed in yesterday's physical CSV would disable healthy entries.
//! The market trading-date projection is shared with auxiliary minute
//! validation so US daytime wrap cannot silently use the ET wall date.
use chrono::{DateTime, NaiveDate, Utc};

pub(crate) fn session_venue(session: &str) -> Result<&'static str, String> {
    match session {
        "J" => Ok("krx"),
        "NX" => Ok("nxt"),
        "UN" => Ok("unified"),
        "regular" | "premarket" | "after" | "daytime" => Ok("us"),
        _ => Err("candle_freshness: market_session unavailable".into()),
    }
}

pub(crate) fn trading_date(
    session: &str,
    now: DateTime<Utc>,
    intraday: bool,
) -> Result<NaiveDate, String> {
    let venue = session_venue(session)?;
    if venue == "us" {
        if intraday && session == "daytime" {
            NaiveDate::parse_from_str(
                &crate::us_session::at(now.timestamp()).trading_date,
                "%Y-%m-%d",
            )
            .map_err(|e| e.to_string())
        } else {
            Ok(now
                .with_timezone(&chrono_tz::America::New_York)
                .date_naive())
        }
    } else {
        Ok(now.with_timezone(&chrono_tz::Asia::Seoul).date_naive())
    }
}

pub(crate) fn check(
    candles: &[crate::candle::Candle],
    required: &Result<i64, String>,
) -> Result<(), String> {
    let required = *required.as_ref().map_err(Clone::clone)?;
    if candles
        .iter()
        .any(|c| c.ts == required && c.close.is_finite() && c.close > 0.0)
    {
        Ok(())
    } else {
        tracing::debug!(required, newest = ?candles.last().map(|c| c.ts), "required closed candle missing");
        Err("필요한 최근 완성봉 없음".to_string())
    }
}

#[cfg(test)]
mod tests {
    use super::check;

    #[test]
    fn n7f_check_rejects_prior_session_bar_for_latest_required_end() {
        // Preserve the live check assertion from the retired required_end test:
        // 2026-09-02 15:30 KST history cannot satisfy 2026-09-03 10:04 KST.
        let history: i64 = 1788330600;
        let latest: i64 = 1788397440;
        assert!(check(
            &[crate::candle::Candle::new(
                history, 100.0, 100.0, 100.0, 100.0, 0.0
            )],
            &Ok(latest)
        )
        .is_err());
    }
}
