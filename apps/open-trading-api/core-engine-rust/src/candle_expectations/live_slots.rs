//! U11 live display uses one calendar generation without weakening official C.
//! The outer envelope comes from effective execution windows, never slot floors
//! or a second clock table. Unknown on either UN axis prohibits a fabricated grid.
use super::*;

#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct LiveAxis {
    pub venue: String,
    pub state: String,
    pub basis: Option<String>,
    pub proof_id: Option<String>,
    pub boundary_proof_id: Option<String>,
}
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct ExecutionWindow {
    pub venue: String,
    pub window_ref: String,
    pub start_ts: i64,
    pub end_ts: i64,
    pub emission: String,
}
#[derive(Clone, Debug, Serialize, Deserialize)]
pub struct LiveSlots {
    pub calendar_state: String,
    pub calendar_basis: Option<String>,
    pub calendar_proof: CalendarEvidence,
    pub calendar_axes: Vec<LiveAxis>,
    pub start_ts: Option<i64>,
    pub end_ts: Option<i64>,
    pub slots: Vec<Slot>,
    pub execution_windows: Vec<ExecutionWindow>,
    pub reason: Option<String>,
}

/// Apply calendar overrides once for official slots and both live market readers.
pub(super) fn effective_windows(
    contract: &Contract,
    entry: &MarketCalendarEntry,
) -> Result<Vec<Window>> {
    if crate::wts_official_native::tagged(entry) {
        return crate::wts_official_native::windows(entry, contract);
    }
    let axis = if entry.market == "us" {
        "us"
    } else {
        &entry.venue
    };
    let defaults = contract.axes.get(axis).context("unknown window axis")?;
    let Some(overrides) = &entry.boundary_overrides else {
        return Ok(defaults.clone());
    };
    overrides
        .windows
        .iter()
        .map(|w| {
            let declared = defaults
                .iter()
                .find(|d| d.code == w.window_code)
                .context("unknown override code")?;
            let offset = declared.start.div_euclid(86400) * 86400;
            let start = clock_seconds(&w.start)? + offset;
            let end = clock_seconds(&w.end)? + offset;
            // N1 replacement windows are half-open intervals. An auction's
            // end is its print boundary, just as source_window_ref declares.
            // A one-second interval explicitly represents the point itself.
            let (start, end) = if declared.emission == "SinglePrintAtBoundary" {
                let point = if end - start == 1 { start } else { end };
                (point, point + 1)
            } else {
                (start, end)
            };
            Ok(Window {
                code: w.window_code.clone(),
                start,
                end,
                emission: declared.emission.clone(),
            })
        })
        .collect()
}

/// Market adapters supply calendar evidence and an explicit timezone; no clock fallback.
pub(crate) fn effective_execution_windows(
    contract: &Contract,
    entry: &MarketCalendarEntry,
    date: NaiveDate,
    zone: Tz,
) -> Result<Vec<ExecutionWindow>> {
    effective_windows(contract, entry)?
        .into_iter()
        .filter(|w| w.emission != "None")
        .map(|w| {
            let start = local_epoch(date, w.start, zone)
                .context("ambiguous_or_nonexistent_boundary")?;
            Ok(ExecutionWindow {
                venue: entry.venue.clone(),
                window_ref: w.code,
                start_ts: start,
                end_ts: if w.emission == "SinglePrintAtBoundary" {
                    start
                } else {
                    local_epoch(date, w.end, zone)
                    .context("ambiguous_or_nonexistent_boundary")?
                },
                emission: w.emission,
            })
        })
        .collect()
}

/// One live admission boundary for slot expectations and session authority.
/// Calendar identity, proof, overrides and timezone remain explicit inputs.
pub(crate) fn live_entry_windows(
    contract: &Contract,
    entry: &MarketCalendarEntry,
    market: &str,
    venue: &str,
    date: NaiveDate,
    zone: Tz,
) -> Result<Vec<ExecutionWindow>> {
    if entry.market != market || entry.venue != venue
        || entry.date != date.format("%Y%m%d").to_string()
    {
        bail!("calendar_coordinate_mismatch");
    }
    crate::wts_calendar::validate_live_entry(contract, entry)?;
    if !entry.state.is_open() {
        return Ok(vec![]);
    }
    effective_execution_windows(contract, entry, date, zone)
}

impl<C: Calendar> ExpectationEngine<C> {
    pub fn expected_live_slots(
        &self,
        market_session: &str,
        trading_date: NaiveDate,
        interval: &str,
    ) -> Result<LiveSlots> {
        let session = MarketSession::parse(market_session)?;
        let step = minute_step(interval)?;
        let venues: &[&str] = match session {
            MarketSession::J => &["krx"],
            MarketSession::Nx => &["nxt"],
            MarketSession::Un => &["krx", "nxt"],
            _ => &["regular"],
        };
        let mut entries = Vec::new();
        let mut axes = Vec::new();
        let mut reason = None;
        for venue in venues {
            let entry = self
                .calendar
                .entry(session.market(), venue, trading_date)
                .and_then(|e| {
                    live_entry_windows(&self.contract, &e, session.market(), venue,
                        trading_date, session.zone())?;
                    Ok(e)
                });
            match entry {
                Ok(e) => {
                    axes.push(LiveAxis {
                        venue: (*venue).into(),
                        state: if e.state.is_open() {
                            "KnownOpen"
                        } else {
                            "KnownClosed"
                        }
                        .into(),
                        basis: Some(e.state.basis().into()),
                        proof_id: Some(e.proof.proof_id.clone()),
                        boundary_proof_id: e
                            .boundary_overrides
                            .as_ref()
                            .map(|b| b.boundary_proof_id.clone()),
                    });
                    entries.push(e);
                }
                Err(e) => {
                    reason = Some(e.to_string());
                    axes.push(LiveAxis {
                        venue: (*venue).into(),
                        state: "Unknown".into(),
                        basis: None,
                        proof_id: None,
                        boundary_proof_id: None,
                    });
                }
            }
        }
        let mut result = LiveSlots {
            calendar_state: "Unknown".into(),
            calendar_basis: None,
            calendar_proof: self.proof(entries.iter().map(DateProof::from).collect()),
            calendar_axes: axes,
            start_ts: None,
            end_ts: None,
            slots: vec![],
            execution_windows: vec![],
            reason,
        };
        if result.reason.is_some() {
            return Ok(result);
        }
        let first = entries[0].state.basis();
        result.calendar_basis = Some(
            if entries.iter().all(|e| e.state.basis() == first) {
                first
            } else {
                "mixed"
            }
            .into(),
        );
        for entry in entries.iter().filter(|e| e.state.is_open()) {
            for window in
                live_entry_windows(&self.contract, entry, session.market(), &entry.venue, trading_date, session.zone())?
                    .into_iter()
                    .filter(|w| session.window_matches(&w.window_ref))
            {
                result.start_ts = Some(
                    result
                        .start_ts
                        .map_or(window.start_ts, |v| v.min(window.start_ts)),
                );
                result.end_ts = Some(
                    result
                        .end_ts
                        .map_or(window.end_ts, |v| v.max(window.end_ts)),
                );
                result.execution_windows.push(window);
            }
        }
        result.slots = self.assemble_slots(session, trading_date, step, &entries)?;
        result.calendar_state = if result.slots.is_empty() {
            "KnownClosed"
        } else {
            "KnownOpen"
        }
        .into();
        if result.slots.is_empty() {
            result.start_ts = None;
            result.end_ts = None;
        }
        Ok(result)
    }
}
