//! WTS live calendar entry admission.
use crate::wts_calendar::types::MarketCalendarEntry;
use anyhow::Result;

/// Public live-date seam. Projected dates may authorize current operations;
/// the historical reader continues to require confirmed evidence and C.
pub fn market_live_entry(
    root: &str,
    market: &str,
    venue: &str,
    date: &str,
) -> Result<MarketCalendarEntry> {
    let snapshot = crate::wts_calendar::load(root)?;
    let entry = snapshot.entry(market, venue, date)?;
    crate::wts_calendar::validate_live_entry(&snapshot.contract, &entry)?;
    Ok(entry)
}
