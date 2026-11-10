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
type DisplaySession = crate::chart_observation::ObservationWindow;

pub(super) fn input(root: &str, r: &Request, batch: &provider::Batch) -> Result<Option<MinuteDisplayInput>> {
    if r.key.market != "kr" || r.key.index() || !r.key.timeframe.ends_with('m') {
        return Ok(None);
    }
    // Schedule slots describe display positions, never permission to expose rows.
    let engine = expectation_engine(root).ok();
    let mut output = MinuteDisplayInput { minutes: vec![], sessions: vec![], api_authority_before: r.as_of.timestamp().div_euclid(60) * 60 };
    let mut date = r.from;
    while date <= r.to {
        let completed = batch.completed_minute_days.contains(&date);
        if let Some(SlotOutcome::Available { slots, .. }) = engine.as_ref()
            .and_then(|engine| engine.expected_slots(&r.key.session, date, "1m").ok()) {
            let mut previous_end = None;
            let mut previous_windows = std::collections::BTreeSet::new();
            for slot in slots.into_iter().filter(|s| s.ts <= r.as_of.timestamp()) {
                let windows = slot.provenance.iter().map(|p| (p.venue.clone(), p.window_ref.clone())).collect::<std::collections::BTreeSet<_>>();
                if previous_end != Some(slot.ts) || previous_windows.is_disjoint(&windows) {
                    output.sessions.push(DisplaySession {
                        session: format!("{}:{}:{}", r.key.axis, date, slot.ts), trading_date: date.to_string(),
                        window_start: slot.ts, window_end: slot.ts_end, first_trade_ts: None,
                        api_authority_before: output.api_authority_before,
                        complete: completed, pagination_complete: completed, session_start_reached: completed,
                        supply_policy_clear: true, parsing_ok: true,
                    });
                }
                previous_end = Some(slot.ts_end);
                previous_windows = windows;
                let session = output.sessions.last_mut().context("display session")?;
                session.window_end = slot.ts_end;
                if batch.absences.get(&slot.ts).is_some_and(|h| *h != Health::NoTrade) {
                    session.supply_policy_clear = false;
                }
                session.refresh_completion(true);
            }
        }
        // Include every received source row, even when the calendar is missing,
        // the day is incomplete, or a provider label falls outside its slots.
        let rows = batch.bars.values().filter(|c| provider::bar_date(&r.key, c.ts).ok() == Some(date))
            .copied().collect::<Vec<_>>();
        let mut observed_session = None;
        for candle in &rows {
            let index = output.sessions.iter().position(|s| s.trading_date == date.to_string()
                && s.window_start <= candle.ts && candle.ts < s.window_end);
            let index = index.unwrap_or_else(|| *observed_session.get_or_insert_with(|| {
                output.sessions.push(DisplaySession {
                    session: format!("{}:{}:observed", r.key.axis, date), trading_date: date.to_string(),
                    window_start: rows[0].ts, window_end: rows.last().unwrap().ts + 60,
                    first_trade_ts: None, api_authority_before: output.api_authority_before,
                    complete: false, pagination_complete: completed, session_start_reached: false,
                    supply_policy_clear: true, parsing_ok: true,
                });
                output.sessions.len() - 1
            }));
            let session = &mut output.sessions[index];
            if candle.volume > 0.0 { session.first_trade_ts.get_or_insert(candle.ts); }
            output.minutes.push(DisplaySourceMinute { candle: *candle,
                session: session.session.clone(), trading_date: date,
                finality: if candle.ts + 60 <= r.as_of.timestamp() { "final" } else { "forming" },
            });
        }
        date = date.succ_opt().context("date overflow")?;
    }
    Ok(Some(output))
}
