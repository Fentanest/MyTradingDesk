//! Calendar wire DTOs shared with the WTS gateway artifact.
use crate::calendar_contract::BoundaryOverrides;
use serde::{Deserialize, Serialize};

#[derive(Clone, Copy, Debug, Deserialize, Serialize, PartialEq, Eq)]
#[serde(rename_all = "snake_case")]
pub enum CalendarState {
    ConfirmedOpen,
    ConfirmedClosed,
    RuleProjectedOpen,
    RuleProjectedClosed,
    Unverified,
}

impl CalendarState {
    pub fn is_confirmed(self) -> bool {
        matches!(self, Self::ConfirmedOpen | Self::ConfirmedClosed)
    }
    pub fn is_open(self) -> bool {
        matches!(self, Self::ConfirmedOpen | Self::RuleProjectedOpen)
    }
    pub fn basis(self) -> &'static str {
        match self {
            Self::ConfirmedOpen | Self::ConfirmedClosed => "confirmed",
            Self::RuleProjectedOpen | Self::RuleProjectedClosed => "rule_projected",
            Self::Unverified => "unverified",
        }
    }
}

#[derive(Clone, Debug, Deserialize, Serialize, PartialEq, Eq)]
pub struct CalendarProof {
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub import: Option<super::import::Evidence>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub official: Option<crate::wts_official_native::OfficialEvidence>,
    pub proof_id: String,
    pub kind: String,
    pub provider_record_refs: Vec<String>,
    pub raw_response_refs: Vec<String>,
    pub request_hashes: Vec<String>,
    pub response_hashes: Vec<String>,
    pub end_proofs: Vec<String>,
    pub source_refs: Vec<String>,
    pub source_row_hashes: Vec<String>,
}

#[derive(Clone, Debug, Deserialize, Serialize, PartialEq, Eq)]
pub struct HolidayCoverage {
    pub coverage_kind: String,
    pub observed_years: Vec<i32>,
    pub coverage_years: Vec<i32>,
    pub observed_at: String,
}

#[derive(Clone, Debug, Deserialize, Serialize, PartialEq, Eq)]
pub struct HolidayObservationProof {
    pub proof_id: String,
    pub raw_response_ref: String,
    pub raw_response_hash: String,
    pub semantic_request_hash: String,
}

#[derive(Clone, Debug, Deserialize, Serialize, PartialEq, Eq)]
pub struct HolidayObservation {
    pub kind: String,
    pub regular_close_local: Option<String>,
    pub timezone: String,
    pub after_close_local: Option<String>,
    pub source: String,
    pub proof: HolidayObservationProof,
    pub coverage: HolidayCoverage,
}

#[derive(Clone, Debug, Deserialize, Serialize, PartialEq, Eq)]
pub struct MarketCalendarEntry {
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub basis: String,
    pub market: String,
    pub venue: String,
    pub date: String,
    pub state: CalendarState,
    pub source: String,
    pub proof: CalendarProof,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub boundary_overrides: Option<BoundaryOverrides>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub holiday_observation: Option<HolidayObservation>,
}
