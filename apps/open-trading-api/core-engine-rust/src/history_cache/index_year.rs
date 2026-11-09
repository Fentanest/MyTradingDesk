//! U35 consumption-only copy of candle ed736cfb index_year.rs.
//! WTS authority is its own fresh LS t3518 M response, not a candle store proof.
use super::*;
use chrono::{Datelike, TimeZone};

#[cfg(test)]
#[path = "tests/index_year.rs"]
mod tests;

fn closed_at(year: i32) -> Result<i64, String> {
    chrono_tz::America::New_York
        .with_ymd_and_hms(year + 1, 1, 1, 0, 0, 0)
        .single()
        .map(|date| date.timestamp())
        .ok_or_else(|| "YEAR_SOURCE_UNVERIFIED: invalid year".into())
}

/// Same boundary as the consumed Bar's settlement_at and candle index_year.
pub(crate) fn visible_at(ts: i64) -> i64 {
    DateTime::from_timestamp(ts, 0)
        .and_then(|date| closed_at(date.year()).ok())
        .unwrap_or(i64::MAX)
}

/// Date labels are UTC Jan 1; visibility is next Jan 1 midnight in New York.
fn closed_years(rows: &[Candle], as_of: i64) -> Result<Vec<Candle>, String> {
    let mut years: BTreeMap<i32, BTreeMap<u32, &Candle>> = BTreeMap::new();
    for row in rows {
        let date = DateTime::from_timestamp(row.ts, 0)
            .ok_or("YEAR_SOURCE_UNVERIFIED: invalid monthly timestamp")?;
        if years
            .entry(date.year())
            .or_default()
            .insert(date.month(), row)
            .is_some()
        {
            return Err(format!(
                "YEAR_MONTHS_DUPLICATE: {}-{}",
                date.year(),
                date.month()
            ));
        }
    }
    if years.is_empty() {
        return Err("YEAR_MONTHS_INCOMPLETE: empty monthly input".into());
    }
    if years
        .keys()
        .zip(years.keys().skip(1))
        .any(|(a, b)| *b != *a + 1)
    {
        return Err("YEAR_MONTHS_INCOMPLETE: missing year in monthly coverage".into());
    }
    let mut result = Vec::new();
    for (year, months) in years {
        if as_of < closed_at(year)? {
            return Err(format!("YEAR_NOT_CLOSED: {year}"));
        }
        if months.len() != 12 {
            return Err(format!(
                "YEAR_MONTHS_INCOMPLETE: {year}: {}/12",
                months.len()
            ));
        }
        if months.values().any(|c| !valid_bar(c)) {
            return Err(format!("YEAR_SOURCE_UNVERIFIED: {year}: monthly OHLCV"));
        }
        let traded: Vec<_> = months.values().filter(|c| c.volume > 0.0).collect();
        let last_close = months[&12].close;
        result.push(Candle::new(
            Utc.with_ymd_and_hms(year, 1, 1, 0, 0, 0)
                .single()
                .unwrap()
                .timestamp(),
            traded.first().map_or(last_close, |c| c.open),
            traded.iter().map(|c| c.high).reduce(f64::max).unwrap_or(last_close),
            traded.iter().map(|c| c.low).reduce(f64::min).unwrap_or(last_close),
            traded.last().map_or(last_close, |c| c.close),
            months.values().map(|c| c.volume).sum(),
        ));
    }
    Ok(result)
}

fn require_coverage(candles: &[Candle], start: NaiveDate, end: NaiveDate) -> Result<(), String> {
    let years: std::collections::BTreeSet<_> = candles
        .iter()
        .filter_map(|c| DateTime::from_timestamp(c.ts, 0))
        .map(|date| date.year())
        .collect();
    if (start.year()..=end.year()).any(|year| !years.contains(&year)) {
        return Err("SERIES_INPUT_UNAVAILABLE: overseas index Y requested coverage".into());
    }
    Ok(())
}

fn consume(
    request: &Request,
    monthly: &Request,
    batch: provider::Batch,
) -> Result<Vec<Bar>, String> {
    let (key, rows) = batch
        .confirmed_index_months
        .ok_or("YEAR_SOURCE_UNVERIFIED: confirmed LS monthly response unavailable")?;
    if key != monthly.key
        || !key.adjusted
        || batch.pending_before.is_some()
        || batch.rights_changed
        || !batch.absences.is_empty()
    {
        return Err("YEAR_SOURCE_UNVERIFIED: monthly coordinate/basis/coverage".into());
    }
    // t3518 has no start/end fields. Restrict by year labels, never row count.
    let rows: Vec<_> = rows
        .into_iter()
        .filter(|c| {
            DateTime::from_timestamp(c.ts, 0)
                .is_none_or(|d| (request.from.year()..=request.to.year()).contains(&d.year()))
        })
        .collect();
    let candles = closed_years(&rows, request.as_of.timestamp())?;
    require_coverage(&candles, request.from, request.to)?;
    candles
        .into_iter()
        .map(|candle| {
            let year = DateTime::from_timestamp(candle.ts, 0).unwrap().year();
            Ok(Bar {
                candle,
                state: PeriodState::Closed,
                settlement_at: closed_at(year)?,
                current_bar: false,
            })
        })
        .collect()
}

pub(super) async fn read<P: provider::Provider>(request: &Request, p: &mut P) -> Result<Response> {
    let mut response = Response::new(request);
    // Explicit requests for a forming year fail even if the provider omits it.
    if request.as_of.timestamp().min(Utc::now().timestamp())
        < closed_at(request.to.year()).map_err(anyhow::Error::msg)?
    {
        return Ok(response.fail(Health::Unverified, "YEAR_NOT_CLOSED"));
    }
    let mut monthly = request.clone();
    monthly.key.timeframe = "M".into();
    monthly.from = NaiveDate::from_ymd_opt(request.from.year(), 1, 1).context("invalid year")?;
    monthly.to = NaiveDate::from_ymd_opt(request.to.year(), 12, 31).context("invalid year")?;
    monthly.min_bars = 12;
    let mut calls = 0;
    let fetched = p.fetch(&monthly, &mut calls).await;
    response.provider_calls = calls;
    let batch = match fetched {
        Ok(batch) => batch,
        Err(error) => {
            let reason = if error.reason.starts_with("YEAR_") {
                error.reason.to_string()
            } else {
                format!("YEAR_SOURCE_UNVERIFIED: {}", error.reason)
            };
            return Ok(response.fail(error.health, &reason));
        }
    };
    response.bars = match consume(request, &monthly, batch) {
        Ok(bars) => bars,
        Err(error) => return Ok(response.fail(Health::Unverified, &error)),
    };
    if response.bars.len() < request.min_bars {
        return Ok(response.fail(
            Health::Gap,
            "SERIES_INPUT_UNAVAILABLE: overseas index Y minimum bars",
        ));
    }
    response.last_required_closed_ts = response.bars.last().map(|b| b.candle.ts);
    response.continuity = response
        .bars
        .iter()
        .map(|b| Continuity {
            ts: b.candle.ts,
            state: Health::Healthy,
        })
        .collect();
    response.continuity_from = Some(monthly.from);
    response.health = Health::Healthy;
    response.verified = true;
    response.block_new_buy = false;
    response.block_additional_entry = false;
    Ok(response)
}
