//! Market-common API observation window, never a persistence/strategy proof.
//! Adapters supply calendar windows and provider termination evidence.
use serde::{Deserialize, Serialize};

/// Interruption-reason wire vocabulary shared by every market adapter. The
/// listing order is the priority that [`ObservationWindow::reason`] applies.
pub(crate) mod reason {
    pub(crate) const PARSING_FAILED: &str = "parsing_failed";
    pub(crate) const SUPPLY_PAUSED: &str = "supply_paused";
    pub(crate) const PAGINATION_INCOMPLETE: &str = "pagination_incomplete";
    pub(crate) const SESSION_START_NOT_REACHED: &str = "session_start_not_reached";
    pub(crate) const SESSION_NOT_STARTED: &str = "session_not_started";
    pub(crate) const NO_TRADES_OR_NOT_PROVIDED: &str = "no_trades_or_not_provided";
    pub(crate) const API_OBSERVED: &str = "api_observed";
}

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
        use reason::*;
        if !self.parsing_ok { PARSING_FAILED }
        else if !self.supply_policy_clear { SUPPLY_PAUSED }
        else if !self.pagination_complete { PAGINATION_INCOMPLETE }
        else if !self.session_start_reached { SESSION_START_NOT_REACHED }
        else if self.window_end == self.window_start { SESSION_NOT_STARTED }
        else if !has_rows { NO_TRADES_OR_NOT_PROVIDED }
        else { API_OBSERVED }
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

#[cfg(test)]
mod tests {
    use super::*;

    fn window() -> ObservationWindow {
        ObservationWindow {
            session: "regular".into(),
            trading_date: "2026-11-12".into(),
            window_start: 100,
            window_end: 200,
            first_trade_ts: Some(120),
            api_authority_before: 120,
            complete: true,
            pagination_complete: true,
            session_start_reached: true,
            supply_policy_clear: true,
            parsing_ok: true,
        }
    }

    // Fixed wire snapshots taken from the base commit. A field rename, reorder,
    // or null change must fail here, not silently reach a consumer.
    #[test]
    fn observation_window_wire_is_byte_identical() {
        assert_eq!(
            serde_json::to_string(&window()).unwrap(),
            r#"{"session":"regular","trading_date":"2026-11-12","window_start":100,"window_end":200,"first_trade_ts":120,"api_authority_before":120,"complete":true,"pagination_complete":true,"session_start_reached":true,"supply_policy_clear":true,"parsing_ok":true}"#
        );
    }

    #[test]
    fn chart_acquisition_wire_is_byte_identical() {
        let row = crate::candle::Candle::new(60, 1.0, 2.0, 0.5, 1.5, 10.0);
        let mut acquisition = ChartAcquisition {
            contract: "minute_first_page_v1",
            state: "partial",
            acquisition_id: "acq".into(),
            revision: 2,
            continuation: None,
            api_authority_before: 120,
            request_generation: 7,
            deadline_ms: 1_760_000_000_000,
            provider_calls_total: 3,
            display_rows: vec![row],
            complete: false,
            pagination_complete: false,
        };
        assert_eq!(
            serde_json::to_string(&acquisition).unwrap(),
            r#"{"contract":"minute_first_page_v1","state":"partial","acquisition_id":"acq","revision":2,"continuation":null,"api_authority_before":120,"request_generation":7,"deadline_ms":1760000000000,"provider_calls_total":3,"display_rows":[{"ts":60,"open":1.0,"high":2.0,"low":0.5,"close":1.5,"volume":10.0}],"complete":false,"pagination_complete":false}"#
        );
        acquisition.continuation = Some("tok".into());
        assert_eq!(
            serde_json::to_string(&acquisition).unwrap(),
            r#"{"contract":"minute_first_page_v1","state":"partial","acquisition_id":"acq","revision":2,"continuation":"tok","api_authority_before":120,"request_generation":7,"deadline_ms":1760000000000,"provider_calls_total":3,"display_rows":[{"ts":60,"open":1.0,"high":2.0,"low":0.5,"close":1.5,"volume":10.0}],"complete":false,"pagination_complete":false}"#
        );
    }

    #[test]
    fn reason_vocabulary_and_priority_are_unchanged() {
        assert_eq!(
            [
                reason::PARSING_FAILED,
                reason::SUPPLY_PAUSED,
                reason::PAGINATION_INCOMPLETE,
                reason::SESSION_START_NOT_REACHED,
                reason::SESSION_NOT_STARTED,
                reason::NO_TRADES_OR_NOT_PROVIDED,
                reason::API_OBSERVED,
            ],
            [
                "parsing_failed",
                "supply_paused",
                "pagination_incomplete",
                "session_start_not_reached",
                "session_not_started",
                "no_trades_or_not_provided",
                "api_observed",
            ]
        );
        // Each case only violates the field that should win at its position.
        let mut w = window();
        assert_eq!(w.reason(true), "api_observed");
        assert_eq!(w.reason(false), "no_trades_or_not_provided");
        w.window_end = w.window_start;
        assert_eq!(w.reason(true), "session_not_started");
        w.session_start_reached = false;
        assert_eq!(w.reason(true), "session_start_not_reached");
        w.pagination_complete = false;
        assert_eq!(w.reason(true), "pagination_incomplete");
        w.supply_policy_clear = false;
        assert_eq!(w.reason(true), "supply_paused");
        w.parsing_ok = false;
        assert_eq!(w.reason(true), "parsing_failed");
    }
}
