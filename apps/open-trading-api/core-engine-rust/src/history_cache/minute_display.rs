//! Provider-format adapter only. UC-5 projection lives in the market-common UI.
use super::*;

#[derive(Clone, Debug, Serialize)]
pub struct MinuteDisplayInput {
    pub minutes: Vec<DisplaySourceMinute>,
    pub sessions: Vec<DisplaySession>,
    pub api_authority_before: i64,
}
#[derive(Clone, Debug, Serialize)]
pub struct DisplaySourceMinute {
    pub candle: Candle,
    pub session: String,
    pub trading_date: NaiveDate,
    pub finality: &'static str,
}
#[derive(Clone, Debug, Serialize)]
pub struct DisplaySession {
    pub session: String,
    pub trading_date: NaiveDate,
    pub window_start: i64,
    pub window_end: i64,
    pub first_trade_ts: Option<i64>,
    pub api_authority_before: i64,
    pub complete: bool,
    pub pagination_complete: bool,
    pub session_start_reached: bool,
    pub supply_policy_clear: bool,
    pub parsing_ok: bool,
}

pub(super) fn input(root: &str, r: &Request, batch: &provider::Batch) -> Result<Option<MinuteDisplayInput>> {
    if r.key.market != "kr" || r.key.index() || batch.pending_before.is_some()
        || !matches!(r.key.timeframe.as_str(), "1m" | "3m" | "5m" | "15m" | "30m" | "60m") {
        return Ok(None);
    }
    let engine = expectation_engine(root)?;
    let mut output = MinuteDisplayInput { minutes: vec![], sessions: vec![], api_authority_before: r.as_of.timestamp().div_euclid(60) * 60 };
    let mut date = r.from.max(continuity_start(root, r)?);
    while date <= r.to {
        if !batch.completed_minute_days.contains(&date) { return Ok(None); }
        if let SlotOutcome::Available { slots, .. } = engine.expected_slots(&r.key.session, date, "1m")? {
            let mut previous_end = None;
            let mut previous_windows = std::collections::BTreeSet::new();
            for slot in slots.into_iter().filter(|s| s.ts <= r.as_of.timestamp()) {
                let windows = slot.provenance.iter().map(|p| (p.venue.clone(), p.window_ref.clone())).collect::<std::collections::BTreeSet<_>>();
                if previous_end != Some(slot.ts) || previous_windows.is_disjoint(&windows) {
                    output.sessions.push(DisplaySession {
                        session: format!("{}:{}:{}", r.key.axis, date, slot.ts), trading_date: date,
                        window_start: slot.ts, window_end: slot.ts_end, first_trade_ts: None,
                        api_authority_before: output.api_authority_before,
                        complete: true, pagination_complete: true, session_start_reached: true,
                        supply_policy_clear: true, parsing_ok: true,
                    });
                }
                previous_end = Some(slot.ts_end);
                previous_windows = windows;
                let session = output.sessions.last_mut().context("display session")?;
                session.window_end = slot.ts_end;
                if batch.absences.get(&slot.ts).is_some_and(|h| *h != Health::NoTrade) {
                    session.supply_policy_clear = false; session.complete = false;
                }
                if let Some(candle) = batch.bars.get(&slot.ts).filter(|c| c.volume > 0.0) {
                    session.first_trade_ts.get_or_insert(slot.ts);
                    output.minutes.push(DisplaySourceMinute { candle: *candle,
                        session: session.session.clone(), trading_date: date,
                        finality: if slot.settled_at <= r.as_of.timestamp() { "final" } else { "forming" },
                    });
                }
            }
        }
        date = date.succ_opt().context("date overflow")?;
    }
    Ok(Some(output))
}
