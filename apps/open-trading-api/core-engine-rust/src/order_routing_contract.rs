//! Shared domestic order session/venue routing evaluator (WTS #2 CM-02 Phase 1).
//! Implements D515~D518 and N2/N3/N6 identically to Go `order_routing_contract.go`
//! from `contracts/order-session-routing-contract.json`.

use std::collections::HashMap;
use std::sync::OnceLock;

use serde::Deserialize;

#[derive(Debug, Clone, Deserialize)]
pub struct OrderSessionRoutingContract {
    #[allow(dead_code)]
    pub version: u32,
    pub domestic_routing: DomesticRoutingSpec,
    #[serde(default)]
    #[allow(dead_code)]
    pub parity_cases: Vec<ParityCase>,
}

#[derive(Debug, Clone, Deserialize)]
pub struct DomesticRoutingSpec {
    pub brokers: Vec<String>,
    pub axis_states: Vec<String>,
    pub requested_venues: Vec<String>,
    pub intents: Vec<String>,
    pub krx_continuous_phases: Vec<String>,
    #[allow(dead_code)]
    pub krx_offhours_phases: Vec<String>,
    pub nxt_open_phases: Vec<String>,
    pub sor_required_phases: SorRequiredPhases,
    pub broker_codes: HashMap<String, BrokerCodeSpec>,
}

#[derive(Debug, Clone, Deserialize)]
pub struct SorRequiredPhases {
    pub krx: String,
    pub nxt: String,
}

#[derive(Debug, Clone, Deserialize)]
pub struct BrokerCodeSpec {
    #[serde(default)]
    pub account_level: bool,
    #[serde(default)]
    pub continuous: HashMap<String, String>,
    #[serde(default)]
    pub pre_offhours_close: String,
    #[serde(default)]
    pub post_offhours_close: String,
    #[serde(default)]
    pub legacy_post_single: String,
    #[serde(default)]
    pub aftermarket: HashMap<String, String>,
    #[serde(default)]
    pub aftermarket_block_reason: String,
    #[serde(default)]
    pub nxt_gtp: HashMap<String, String>,
    #[serde(default)]
    pub supports_sor: bool,
    #[serde(default)]
    pub legacy_post_single_block_reason: String,
}

#[derive(Debug, Clone, PartialEq, Eq, Deserialize)]
pub struct DomesticRoutingInput {
    pub broker: String,
    pub krx_state: String,
    pub krx_phase: String,
    pub nxt_state: String,
    pub nxt_phase: String,
    pub krx_pre_offhours_active: bool,
    pub requested_venue: String,
    pub intent: String,
}

#[derive(Debug, Clone, PartialEq, Eq, Deserialize)]
pub struct DomesticRoutingOutput {
    pub allowed: bool,
    pub decision: String,
    pub resolved_venue: String,
    pub order_type_code: String,
    pub zero_price: bool,
    pub gtp_allowed: bool,
    pub block_reason_code: String,
}

#[derive(Debug, Clone, Deserialize)]
#[allow(dead_code)]
pub struct ParityCase {
    pub id: String,
    pub input: DomesticRoutingInput,
    pub expected: DomesticRoutingOutput,
}

fn contract() -> &'static OrderSessionRoutingContract {
    static CONTRACT: OnceLock<OrderSessionRoutingContract> = OnceLock::new();
    CONTRACT.get_or_init(|| {
        serde_json::from_str(include_str!(
            "../../contracts/order-session-routing-contract.json"
        ))
        .expect("order-session-routing-contract.json must parse")
    })
}

/// Returns whether `seconds` (KST seconds since midnight) falls within the
/// ordinary-day `krx_pre_offhours_window` declared in `domestic-session-contract.json`.
pub fn krx_pre_offhours_active_for_ordinary(seconds: i32) -> bool {
    static WINDOW: OnceLock<(i32, i32)> = OnceLock::new();
    let &(start, end) = WINDOW.get_or_init(|| {
        let value: serde_json::Value = serde_json::from_str(include_str!(
            "../../contracts/domestic-session-contract.json"
        ))
        .expect("domestic-session-contract.json must parse");
        let start_name = value["projections"]["krx_pre_offhours_window"]["start_boundary"]
            .as_str()
            .expect("krx_pre_offhours_window.start_boundary");
        let end_name = value["projections"]["krx_pre_offhours_window"]["end_boundary"]
            .as_str()
            .expect("krx_pre_offhours_window.end_boundary");
        let start_sec = value["boundaries"][start_name]
            .as_i64()
            .expect("krx_pre_offhours_window start boundary") as i32;
        let end_sec = value["boundaries"][end_name]
            .as_i64()
            .expect("krx_pre_offhours_window end boundary") as i32;
        (start_sec, end_sec)
    });
    start <= seconds && seconds < end
}

fn blocked(reason: &str) -> DomesticRoutingOutput {
    DomesticRoutingOutput {
        allowed: false,
        decision: String::new(),
        resolved_venue: String::new(),
        order_type_code: String::new(),
        zero_price: false,
        gtp_allowed: false,
        block_reason_code: reason.to_string(),
    }
}

fn allowed(
    decision: &str,
    resolved_venue: &str,
    order_type_code: &str,
    zero_price: bool,
    gtp_allowed: bool,
) -> DomesticRoutingOutput {
    DomesticRoutingOutput {
        allowed: true,
        decision: decision.to_string(),
        resolved_venue: resolved_venue.to_string(),
        order_type_code: order_type_code.to_string(),
        zero_price,
        gtp_allowed,
        block_reason_code: String::new(),
    }
}

fn contains(list: &[String], needle: &str) -> bool {
    list.iter().any(|item| item == needle)
}

fn evaluate_explicit_venue(
    spec: &DomesticRoutingSpec,
    bc: &BrokerCodeSpec,
    input: &DomesticRoutingInput,
    target_venue: &str,
) -> DomesticRoutingOutput {
    match target_venue {
        "SOR" => {
            if !bc.supports_sor {
                return blocked("venue_not_supported");
            }
            if input.krx_state == "Unknown" || input.nxt_state == "Unknown" {
                return blocked("calendar_unverified");
            }
            // D517 P3-SOR-A: wire SOR only during KRX regular ∩ NXT main.
            if !(input.krx_state == "KnownOpen"
                && input.nxt_state == "KnownOpen"
                && input.krx_phase == spec.sor_required_phases.krx
                && input.nxt_phase == spec.sor_required_phases.nxt)
            {
                return blocked("venue_closed");
            }
            if let Some(code) = bc.continuous.get(&input.intent) {
                allowed("sor_continuous", "SOR", code, false, false)
            } else {
                blocked("unsupported_order_intent")
            }
        }
        "KRX" => {
            // N6: explicit KRX checks KRX axis independently of NXT axis.
            if input.krx_state == "Unknown" {
                return blocked("calendar_unverified");
            }
            if input.krx_state == "KnownClosed" {
                return blocked("market_closed");
            }
            // D515 P1-K1: pre-offhours close (05/61, zero price) requires explicit intent
            // and active pre-offhours window; regular limit/market stays on auction code.
            if input.intent == "pre_offhours_close" {
                if input.krx_pre_offhours_active && !bc.pre_offhours_close.is_empty() {
                    return allowed(
                        "krx_pre_offhours",
                        "KRX",
                        &bc.pre_offhours_close,
                        true,
                        false,
                    );
                }
                return blocked("unsupported_order_intent");
            }
            if contains(&spec.krx_continuous_phases, &input.krx_phase) {
                if let Some(code) = bc.continuous.get(&input.intent) {
                    return allowed("krx_continuous", "KRX", code, false, false);
                }
                return blocked("unsupported_order_intent");
            }
            if input.krx_phase == "post_offhours_close" {
                // D517 P3-PostClose-A: limit only -> 06/81 zero_price=true; market rejected.
                if input.intent == "limit" && !bc.post_offhours_close.is_empty() {
                    return allowed(
                        "krx_post_close",
                        "KRX",
                        &bc.post_offhours_close,
                        true,
                        false,
                    );
                }
                return blocked("unsupported_order_intent");
            }
            if input.krx_phase == "post_offhours_single" {
                // D518 P4: LS legacy 82 limit only; Kiwoom abolished; KIS closed.
                if !bc.legacy_post_single.is_empty() {
                    if input.intent == "limit" {
                        return allowed(
                            "krx_legacy_post_single",
                            "KRX",
                            &bc.legacy_post_single,
                            false,
                            false,
                        );
                    }
                    return blocked("unsupported_order_intent");
                }
                return blocked(if bc.legacy_post_single_block_reason.is_empty() {
                    "session_closed"
                } else {
                    &bc.legacy_post_single_block_reason
                });
            }
            if input.krx_phase == "krx_aftermarket" {
                // D516 P2-A: KIS 41~47; Kiwoom/LS fail-closed unconfirmed.
                if !bc.aftermarket.is_empty() {
                    if let Some(code) = bc.aftermarket.get(&input.intent) {
                        return allowed("krx_aftermarket", "KRX", code, false, false);
                    }
                    return blocked("unsupported_order_intent");
                }
                return blocked(if bc.aftermarket_block_reason.is_empty() {
                    "session_closed"
                } else {
                    &bc.aftermarket_block_reason
                });
            }
            blocked("venue_closed")
        }
        "NXT" => {
            // N6: explicit NXT checks NXT axis independently of KRX axis.
            if input.nxt_state == "Unknown" {
                return blocked("calendar_unverified");
            }
            if input.nxt_state == "KnownClosed" {
                return blocked("market_closed");
            }
            // D517 P3-FailClosed: restricted_order_entry / closed / unknown -> venue_closed.
            if !contains(&spec.nxt_open_phases, &input.nxt_phase) {
                return blocked("venue_closed");
            }
            if input.intent.ends_with("_gtp") {
                if input.nxt_phase == "pre" {
                    if let Some(code) = bc.nxt_gtp.get(&input.intent) {
                        return allowed("nxt_gtp", "NXT", code, false, true);
                    }
                }
                return blocked("unsupported_order_intent");
            }
            // D516 & N3: NXT pre/main/after continuous trading allows both limit and market.
            if let Some(code) = bc.continuous.get(&input.intent) {
                let gtp_allowed = input.nxt_phase == "pre" && !bc.nxt_gtp.is_empty();
                return allowed("nxt_continuous", "NXT", code, false, gtp_allowed);
            }
            blocked("unsupported_order_intent")
        }
        _ => blocked("invalid_requested_venue"),
    }
}

pub fn evaluate_domestic_routing(input: &DomesticRoutingInput) -> DomesticRoutingOutput {
    let spec = &contract().domestic_routing;

    // 1. Strict input validation against contract enums.
    if !contains(&spec.brokers, &input.broker) {
        return blocked("unsupported_broker");
    }
    if !contains(&spec.requested_venues, &input.requested_venue) {
        return blocked("invalid_requested_venue");
    }
    if !contains(&spec.intents, &input.intent) {
        return blocked("invalid_order_intent");
    }
    if !contains(&spec.axis_states, &input.krx_state)
        || !contains(&spec.axis_states, &input.nxt_state)
    {
        return blocked("calendar_unverified");
    }

    let Some(bc) = spec.broker_codes.get(&input.broker) else {
        return blocked("unsupported_broker");
    };

    // 2. Account-level routing (Toss).
    if bc.account_level {
        let Some(code) = bc.continuous.get(&input.intent) else {
            return blocked("unsupported_order_intent");
        };
        let krx_open =
            input.krx_state == "KnownOpen" && contains(&spec.krx_continuous_phases, &input.krx_phase);
        let nxt_open =
            input.nxt_state == "KnownOpen" && contains(&spec.nxt_open_phases, &input.nxt_phase);

        return match input.requested_venue.as_str() {
            "KRX" => {
                if input.krx_state == "Unknown" {
                    blocked("calendar_unverified")
                } else if input.krx_state == "KnownClosed" {
                    blocked("market_closed")
                } else if krx_open {
                    allowed("account_level", "", code, false, false)
                } else {
                    blocked("venue_closed")
                }
            }
            "NXT" => {
                if input.nxt_state == "Unknown" {
                    blocked("calendar_unverified")
                } else if input.nxt_state == "KnownClosed" {
                    blocked("market_closed")
                } else if nxt_open {
                    allowed("account_level", "", code, false, false)
                } else {
                    blocked("venue_closed")
                }
            }
            "" | "SOR" => {
                // N2: unspecified venue fails closed when KRX axis is Unknown.
                if input.krx_state == "Unknown" {
                    blocked("calendar_unverified")
                } else if krx_open || nxt_open {
                    allowed("account_level", "", code, false, false)
                } else if input.krx_state == "KnownClosed" && input.nxt_state == "KnownClosed" {
                    blocked("market_closed")
                } else if input.nxt_state == "Unknown" {
                    blocked("calendar_unverified")
                } else {
                    blocked("session_closed")
                }
            }
            _ => blocked("invalid_requested_venue"),
        };
    }

    // 3. Explicit requested_venue for KIS / Kiwoom / LS.
    if !input.requested_venue.is_empty() {
        return evaluate_explicit_venue(spec, bc, input, &input.requested_venue);
    }

    // 4. Unspecified requested_venue ("") for KIS / Kiwoom / LS.
    // N2: KRX Unknown blocks unspecified routing regardless of NXT state.
    if input.krx_state == "Unknown" {
        return blocked("calendar_unverified");
    }
    if input.krx_state == "KnownClosed" && input.nxt_state == "KnownClosed" {
        return blocked("market_closed");
    }
    // D515 P1-Auto-KRX + N6: KRX continuous (including 08:30~08:40) takes precedence.
    if input.krx_state == "KnownOpen" && contains(&spec.krx_continuous_phases, &input.krx_phase) {
        return evaluate_explicit_venue(spec, bc, input, "KRX");
    }
    // D516 P2-A: krx_aftermarket delegates to KRX (KIS 41~47; Kiwoom/LS fail-closed).
    if input.krx_state == "KnownOpen" && input.krx_phase == "krx_aftermarket" {
        return evaluate_explicit_venue(spec, bc, input, "KRX");
    }
    if input.nxt_state == "Unknown" {
        return blocked("calendar_unverified");
    }
    if input.nxt_state == "KnownOpen" && contains(&spec.nxt_open_phases, &input.nxt_phase) {
        return evaluate_explicit_venue(spec, bc, input, "NXT");
    }
    if input.krx_state == "KnownOpen"
        && matches!(
            input.krx_phase.as_str(),
            "post_offhours_close" | "post_offhours_single" | "pre_offhours_close"
        )
    {
        return evaluate_explicit_venue(spec, bc, input, "KRX");
    }
    blocked("session_closed")
}

#[cfg(test)]
mod tests {
    use super::*;

    const ROUTING_CONTRACT_PATH: &str = "../contracts/order-session-routing-contract.json";

    #[test]
    fn order_routing_contract_parity_cases_all_match() {
        let raw = std::fs::read_to_string(ROUTING_CONTRACT_PATH).unwrap_or_else(|e| {
            panic!("failed to read {ROUTING_CONTRACT_PATH}: {e}");
        });
        assert!(
            !raw.chars()
                .any(|c| ('\u{ac00}'..='\u{d7a3}').contains(&c)
                    || ('\u{1100}'..='\u{11ff}').contains(&c)
                    || ('\u{3130}'..='\u{318f}').contains(&c)),
            "contract JSON must contain 0 Hangul bytes"
        );
        let parsed: OrderSessionRoutingContract =
            serde_json::from_str(&raw).expect("contract JSON must parse");
        assert_eq!(parsed.version, 1);
        assert!(
            !parsed.parity_cases.is_empty(),
            "parity_cases must not be empty"
        );
        for case in &parsed.parity_cases {
            let got = evaluate_domestic_routing(&case.input);
            assert_eq!(
                got, case.expected,
                "parity mismatch for case {:?}\ninput={:?}",
                case.id, case.input
            );
        }
    }

    #[test]
    fn krx_pre_offhours_window_matches_domestic_session_contract() {
        let hms = |h: i32, m: i32, s: i32| h * 3600 + m * 60 + s;
        assert!(!krx_pre_offhours_active_for_ordinary(hms(8, 29, 59)));
        assert!(krx_pre_offhours_active_for_ordinary(hms(8, 30, 0)));
        assert!(krx_pre_offhours_active_for_ordinary(hms(8, 39, 59)));
        assert!(!krx_pre_offhours_active_for_ordinary(hms(8, 40, 0)));
    }
}
