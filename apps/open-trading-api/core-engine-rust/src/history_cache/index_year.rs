//! Consumption-only Y calculation from received monthly rows; never stores Y.
use super::*;
use chrono::{Datelike, TimeZone};

#[cfg(test)]
#[path = "tests/index_year.rs"]
mod tests;

fn closed_at_for(key: &Key, year: i32) -> Result<i64, String> {
    let ts = Utc.with_ymd_and_hms(year, 1, 1, 0, 0, 0).single()
        .ok_or("YEAR_PRICE_INVALID: invalid year")?.timestamp();
    super::bar_timing(key, ts).map(|(_, end)| end).map_err(|e| e.to_string())
}

pub(crate) fn visible_at(ts: i64) -> i64 {
    let key = Key { market: "us".into(), axis: "SPI".into(), symbol: "SPI@SPX".into(),
        timeframe: "Y".into(), adjusted: true, session: "regular".into() };
    DateTime::from_timestamp(ts, 0).and_then(|date| closed_at_for(&key, date.year()).ok())
        .unwrap_or(i64::MAX)
}

/// Market-local (year, month) of `as_of`. The same function serves every market;
/// only the time zone input differs, so a month never starts at UTC midnight.
fn local_year_month(as_of: DateTime<Utc>, zone: chrono_tz::Tz) -> (i32, u32) {
    let local = as_of.with_timezone(&zone);
    (local.year(), local.month())
}

fn market_zone(key: &Key) -> chrono_tz::Tz {
    if key.market == "kr" { chrono_tz::Asia::Seoul } else { chrono_tz::America::New_York }
}

/// Only valid received months contribute; missing months/years are not prices.
/// Each year also reports how many of its expected months were not received:
/// January..December, or ..the market-local current month for the current year.
/// The request carries no evidence of when a series began (listing, index start,
/// provider start), so months before the first received month are reported as
/// missing rather than assumed to be a legitimate start; a partial year is never
/// presented as a complete one.
fn received_years(rows: &[Candle], now: (i32, u32)) -> Result<Vec<(Candle, u32)>, String> {
    let mut years: BTreeMap<i32, BTreeMap<u32, &Candle>> = BTreeMap::new();
    for row in rows {
        let Some(date) = DateTime::from_timestamp(row.ts, 0) else {
            tracing::warn!(ts = row.ts, reason = "YEAR_PRICE_INVALID", "index monthly timestamp quarantined");
            continue;
        };
        if !valid_bar(row) {
            tracing::warn!(ts = row.ts, reason = "YEAR_PRICE_INVALID", "index monthly price row quarantined");
            continue;
        }
        if years.entry(date.year()).or_default().insert(date.month(), row).is_some() {
            return Err(format!("YEAR_MONTHS_DUPLICATE: {}-{}", date.year(), date.month()));
        }
    }
    let mut result = Vec::new();
    for (year, months) in years {
        let traded: Vec<_> = months.values().filter(|c| c.volume > 0.0).collect();
        let last_close = months.values().next_back().unwrap().close;
        let expected = if year == now.0 { now.1 } else { 12 };
        let missing = (1..=expected).filter(|m| !months.contains_key(m)).count() as u32;
        result.push((Candle::new(
            Utc.with_ymd_and_hms(year, 1, 1, 0, 0, 0).single()
                .ok_or("YEAR_PRICE_INVALID: invalid year label")?.timestamp(),
            traded.first().map_or(last_close, |c| c.open),
            traded.iter().map(|c| c.high).reduce(f64::max).unwrap_or(last_close),
            traded.iter().map(|c| c.low).reduce(f64::min).unwrap_or(last_close),
            traded.last().map_or(last_close, |c| c.close),
            months.values().map(|c| c.volume).sum(),
        ), missing));
    }
    Ok(result)
}

pub(super) async fn read<P: provider::Provider>(request: &Request, p: &mut P) -> Result<Response> {
    let mut response = Response::new(request);
    let mut monthly = request.clone();
    monthly.key.timeframe = "M".into();
    monthly.from = NaiveDate::from_ymd_opt(request.from.year(), 1, 1).context("invalid year")?;
    monthly.to = NaiveDate::from_ymd_opt(request.to.year(), 12, 31).context("invalid year")?;
    monthly.min_bars = 1;
    let mut calls = 0;
    let batch = match p.fetch(&monthly, &mut calls).await {
        Ok(batch) => batch,
        Err(error) => {
            response.provider_calls = calls;
            return Ok(response.fail(error.health, error.reason));
        }
    };
    response.provider_calls = calls;
    let row_received = batch.row_received.clone();
    let batch_received_at = batch.received_at;
    let attributed = batch.confirmed_index_months.is_some();
    let rows: Vec<_> = match batch.confirmed_index_months {
        Some((_, rows)) => rows,
        None => batch.bars.into_values().collect(),
    }.into_iter().filter(|c| {
        DateTime::from_timestamp(c.ts, 0)
            .is_none_or(|d| (request.from.year()..=request.to.year()).contains(&d.year()))
    }).collect();
    if !attributed { response.source = "legacy_unattributed".into(); }
    let candles = match received_years(&rows, local_year_month(request.as_of, market_zone(&request.key))) {
        Ok(candles) => candles,
        Err(error) => return Ok(response.fail(Health::Unverified, &error)),
    };
    let missing: BTreeMap<i64, u32> = candles.iter().map(|(c, m)| (c.ts, *m)).collect();
    response.bars = candles.into_iter().map(|(candle, _)| {
        let year = DateTime::from_timestamp(candle.ts, 0).map(|d| d.year());
        let at = rows.iter().filter(|c| DateTime::from_timestamp(c.ts, 0).map(|d| d.year()) == year)
            .map(|c| row_received.get(&c.ts).copied()).collect::<Option<Vec<_>>>()
            .and_then(|times| times.into_iter().max());
        observed_bar_received(request, candle, at).map(|mut bar| { bar.provider_received = true; bar })
    }).collect::<Result<_>>()?;
    // The newest year's value is aggregated from its months: it was last determined
    // when the latest of ITS month rows arrived. Pages carrying only other years (even
    // if they finish later) do not count, and a month without receipt evidence leaves
    // the time unstated.
    if let Some(bar) = response.bars.last() {
        let year = DateTime::from_timestamp(bar.candle.ts, 0).map(|d| d.year());
        let months: Vec<i64> = rows.iter().map(|c| c.ts)
            .filter(|ts| DateTime::from_timestamp(*ts, 0).map(|d| d.year()) == year).collect();
        let times: Vec<DateTime<Utc>> = months.iter()
            .filter_map(|ts| row_received.get(ts).copied().or(if row_received.is_empty() { batch_received_at } else { None }))
            .collect();
        if !months.is_empty() && times.len() == months.len() {
            if let Some(at) = times.into_iter().max() {
                response.latest_received = Some(LatestReceived { ts: bar.candle.ts, at });
            }
        }
    }
    response.last_required_closed_ts = response.bars.iter().rev()
        .find(|b| b.state == PeriodState::Closed).map(|b| b.candle.ts);
    // A year built from fewer months than expected stays visible (received rows are
    // never dropped) but its slot is Gap, so consumers can label it a partial value.
    response.continuity = response.bars.iter().map(|b| Continuity {
        ts: b.candle.ts,
        state: if missing.get(&b.candle.ts).copied().unwrap_or(0) > 0 { Health::Gap } else { Health::Healthy },
    }).collect();
    response.continuity_from = None;
    response.health = Health::Healthy;
    if response.bars.iter().filter(|b| b.state == PeriodState::Closed).count() < request.min_bars {
        response.health = Health::Gap;
        response.reason = Some("insufficient_closed_history".into());
    }
    if batch.pending_before.is_some() {
        response.health = Health::Unverified;
        response.reason = Some("history_backfill_in_progress".into());
    }
    if let Some(failure) = &batch.failure {
        response.health = failure.health;
        response.reason = Some(failure.reason.into());
    }
    // Completion metadata is descriptive, never source-proof admission.
    response.verified = batch.pending_before.is_none() && batch.failure.is_none();
    response.block_new_buy = response.health != Health::Healthy;
    response.block_additional_entry = response.block_new_buy;
    Ok(response)
}
