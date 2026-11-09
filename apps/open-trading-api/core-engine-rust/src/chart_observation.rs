//! Market-common API observation window, never a persistence/strategy proof.
//! Adapters supply calendar windows and provider termination evidence.
use serde::{Deserialize, Serialize};

#[derive(Clone, Debug, PartialEq, Eq, Serialize, Deserialize)]
pub(crate) struct ObservationWindow {
    pub session: String,
    pub trading_date: String,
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
impl ObservationWindow {
    // A KR emission window can include its boundary print; a US prefix must
    // have started. The calendar/label adapter supplies this distinction.
    pub fn refresh_completion(&mut self, observable: bool) {
        self.complete = observable
            && self.pagination_complete
            && self.session_start_reached
            && self.supply_policy_clear
            && self.parsing_ok;
    }
    pub fn reason(&self, has_rows: bool) -> &'static str {
        if !self.parsing_ok { "parsing_failed" }
        else if !self.supply_policy_clear { "supply_paused" }
        else if !self.pagination_complete { "pagination_incomplete" }
        else if !self.session_start_reached { "session_start_not_reached" }
        else if self.window_end == self.window_start { "session_not_started" }
        else if !has_rows { "no_trades_or_not_provided" }
        else { "api_observed" }
    }
}

/// Opt-in transport state. Partial rows have no official/indicator authority.
#[derive(Clone, Debug, Serialize)]
pub(crate) struct ChartAcquisition {
    pub contract: &'static str,
    pub state: &'static str,
    pub acquisition_id: String,
    pub revision: u8,
    pub continuation: Option<String>,
    pub api_authority_before: i64,
    pub request_generation: u64,
    pub deadline_ms: i64,
    pub provider_calls_total: usize,
    pub display_rows: Vec<crate::candle::Candle>,
    pub complete: bool,
    pub pagination_complete: bool,
}
