//! Exact replay of the one-time WTS migration; no collector/generation dependency.
use super::{file_state, Day, FileState};
use crate::calendar_contract::{self, Contract};
use anyhow::{bail, Result};
use serde::Deserialize;
use std::{collections::BTreeMap, fs, path::PathBuf};

pub(super) const SHA256: &str = "1114e5a1e590fc97493699e1fa995c6dbf44b44d6da4e520678fbe4bc16f3419";
const FILE: &str = "wts-calendar-history-frozen-20261019.json";

#[derive(Deserialize)]
struct Document {
    schema_version: u8,
    cutoff: String,
    contract_sha256: String,
    entries: Vec<Day>,
}
pub(super) struct History {
    pub path: PathBuf,
    pub state: FileState,
    rows: BTreeMap<(String, String, String), Day>,
}
pub(super) fn load(contract: &Contract) -> Result<History> {
    let path = calendar_contract::contract_dir().join(FILE);
    let state = file_state(&path)?;
    let raw = fs::read(&path)?;
    if file_state(&path)? != state || calendar_contract::hash(&raw) != SHA256 {
        bail!("wts_frozen_sha256");
    }
    let doc: Document = serde_json::from_slice(&raw)?;
    if doc.schema_version != 1 || doc.cutoff != "20251231" || doc.contract_sha256 != contract.sha256
    {
        bail!("wts_frozen_contract");
    }
    let rows = doc
        .entries
        .into_iter()
        .map(|r| {
            (
                (
                    r.entry.market.clone(),
                    r.entry.venue.clone(),
                    r.entry.date.clone(),
                ),
                r,
            )
        })
        .collect();
    Ok(History { path, state, rows })
}
impl History {
    pub fn validate(&self, row: &Day) -> Result<()> {
        let key = (
            row.entry.market.clone(),
            row.entry.venue.clone(),
            row.entry.date.clone(),
        );
        let Some(expected) = self.rows.get(&key) else {
            bail!("wts_frozen_row_missing")
        };
        if serde_json::to_value(row)? != serde_json::to_value(expected)? {
            bail!("wts_frozen_row_mismatch");
        }
        Ok(())
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::candle_expectations::{DateRange, ExpectationEngine, PeriodOutcome};
    use crate::wts_calendar::types::CalendarState;
    #[test]
    fn frozen_history_without_official_generation() {
        let root = std::env::temp_dir().join(format!("calimp-f1-frozen-{}", std::process::id()));
        fs::create_dir_all(root.join("shared")).unwrap();
        let history = load(&Contract::load().unwrap()).unwrap();
        let doc = super::super::Document {
            schema_version: 1,
            official_generation: String::new(),
            frozen_history_sha256: SHA256.into(),
            contract_sha256: Contract::load().unwrap().sha256,
            generated_at: "2026-10-19T00:00:00Z".into(),
            entries: history.rows.into_values().collect(),
        };
        let path = root.join("shared/wts-calendar.json");
        fs::write(&path, serde_json::to_vec(&doc).unwrap()).unwrap();
        let loaded = super::super::load(root.to_str().unwrap()).unwrap();
        for date in ["20251003", "20251225", "20251231"] {
            let e = loaded.entry("kr", "krx", date).unwrap();
            assert_eq!(e.state, CalendarState::ConfirmedClosed);
            assert!(crate::wts_official_native::admitted(&e));
        }
        let engine =
            ExpectationEngine::with_calendar(loaded, &calendar_contract::contract_dir(), 60)
                .unwrap();
        for timeframe in ["D", "W", "M", "Y"] {
            let result = engine
                .expected_periods(
                    "J",
                    "krx",
                    timeframe,
                    DateRange {
                        start: chrono::NaiveDate::from_ymd_opt(2017, 1, 1).unwrap(),
                        end: chrono::NaiveDate::from_ymd_opt(2025, 12, 28).unwrap(),
                        as_of: chrono::Utc::now(),
                    },
                )
                .unwrap();
            assert!(
                matches!(result, PeriodOutcome::Available { .. }),
                "{timeframe}: {result:?}"
            );
        }
        let mut doc = doc;
        doc.entries[0].entry.proof.proof_id = "tampered".into();
        fs::write(&path, serde_json::to_vec(&doc).unwrap()).unwrap();
        assert!(super::super::load(root.to_str().unwrap()).is_err());
        fs::remove_dir_all(root).unwrap();
    }
}
