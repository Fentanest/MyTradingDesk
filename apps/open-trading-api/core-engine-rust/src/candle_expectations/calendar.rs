//! Read-only N1 snapshot adapter. Reopening the entire ledger for each day of a
//! yearly period was rejected. Cutover and proof validation remain N1-owned.
use super::*;
pub use crate::wts_calendar::types::{CalendarProof, CalendarState, MarketCalendarEntry};
use crate::wts_calendar::validate_boundary;

pub(super) fn nxt_launch_date() -> NaiveDate {
    NaiveDate::from_ymd_opt(2025, 3, 4).unwrap()
}

/// Inject a deterministic authority for backtests; never infer open weekdays.
pub trait Calendar {
    fn entry(&self, market: &str, venue: &str, date: NaiveDate) -> Result<MarketCalendarEntry>;
    /// Settlement may use a rule schedule, but it cannot establish a trading day
    /// or certify historical minute boundaries.
    fn settlement_entry(&self, date: &MarketCalendarEntry) -> Result<MarketCalendarEntry> {
        Ok(date.clone())
    }
}

#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq, PartialOrd, Ord)]
pub struct DateProof {
    pub market: String,
    pub venue: String,
    pub date: NaiveDate,
    pub proof_id: String,
    pub boundary_proof_id: Option<String>,
}

#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
pub struct CalendarEvidence {
    pub candle_slot_contract_sha256: String,
    pub provider_fixture_sha256: String,
    pub proof_id: String,
    pub dates: Vec<DateProof>,
}
impl CalendarEvidence {
    pub(super) fn new(contract_sha: &str, fixture_sha: &str, mut dates: Vec<DateProof>) -> Self {
        dates.sort();
        dates.dedup();
        let bytes = serde_json::to_vec(&(contract_sha, fixture_sha, &dates))
            .expect("scalar proof serialization");
        Self {
            candle_slot_contract_sha256: contract_sha.into(),
            provider_fixture_sha256: fixture_sha.into(),
            proof_id: hash(&bytes),
            dates,
        }
    }
}
impl From<&MarketCalendarEntry> for DateProof {
    fn from(e: &MarketCalendarEntry) -> Self {
        Self {
            market: e.market.clone(),
            venue: e.venue.clone(),
            date: NaiveDate::parse_from_str(&e.date, "%Y%m%d").expect("validated calendar date"),
            proof_id: e.proof.proof_id.clone(),
            boundary_proof_id: e
                .boundary_overrides
                .as_ref()
                .map(|b| b.boundary_proof_id.clone()),
        }
    }
}

pub(super) struct Day {
    pub entries: Vec<MarketCalendarEntry>,
    pub settlement_entries: Vec<MarketCalendarEntry>,
}
impl Day {
    pub fn open(&self) -> bool {
        self.entries.iter().any(|e| e.state.is_open())
    }
    pub fn proofs(&self) -> Vec<DateProof> {
        self.entries
            .iter()
            .chain(&self.settlement_entries)
            .map(DateProof::from)
            .collect()
    }
}

impl<C: Calendar> ExpectationEngine<C> {
    pub(super) fn day(
        &self,
        session: MarketSession,
        date: NaiveDate,
        boundaries: bool,
    ) -> Result<Day> {
        // NXT's opening date is part of the existing N1 cutover contract.
        let venues: &[&str] = match session {
            MarketSession::J => &["krx"],
            MarketSession::Nx => &["nxt"],
            MarketSession::Un if date < nxt_launch_date() => &["krx"],
            MarketSession::Un => &["krx", "nxt"],
            _ => &["regular"],
        };
        let mut entries = Vec::new();
        let mut settlement_entries = Vec::new();
        for venue in venues {
            let e = self
                .calendar
                .entry(session.market(), venue, date)
                .map_err(|err| {
                    if session == MarketSession::Un && err.to_string() == "calendar_unverified" {
                        anyhow::anyhow!("unified_calendar_incomplete")
                    } else {
                        err
                    }
                })?;
            if e.market != session.market()
                || e.venue != *venue
                || e.date != date.format("%Y%m%d").to_string()
            {
                bail!("calendar_coordinate_mismatch");
            }
            if (crate::wts_calendar::import::tagged(&e)
                && !e.proof.import.as_ref().is_some_and(|p| p.admitted))
                || (!e.state.is_confirmed() && !crate::wts_official_native::admitted(&e))
                || e.proof.proof_id.is_empty()
            {
                bail!(if session == MarketSession::Un {
                    "unified_calendar_incomplete"
                } else {
                    "calendar_unverified"
                });
            }
            // Injected authorities must obey the same N1 boundary proof contract.
            validate_boundary(&self.contract, &e)?;
            if boundaries
                && e.state.is_open()
                && e.boundary_overrides.is_none()
                && *venue != "nxt"
                && !crate::wts_official_native::admitted(&e)
                && !crate::wts_calendar::import::ordinary(&e)
                && !crate::wts_calendar::ordinary_kr_schedule(&e)
                && !crate::wts_calendar::historical_ordinary_schedule(&e)
            {
                bail!("boundary_history_unverified");
            }
            if !boundaries && e.state.is_open() {
                let schedule = self.calendar.settlement_entry(&e)?;
                if schedule.market != e.market
                    || schedule.venue != e.venue
                    || schedule.date != e.date
                    || !schedule.state.is_open()
                {
                    bail!("calendar_coordinate_mismatch");
                }
                crate::wts_calendar::validate_live_entry(&self.contract, &schedule)?;
                settlement_entries.push(schedule);
            }
            entries.push(e);
        }
        Ok(Day {
            entries,
            settlement_entries,
        })
    }
}
