//! Same pure N21 decision as Go; consumes the shared contract and input table.
//! This library has no transport, HALT release or ledger mutation authority.
use rust_decimal::Decimal;
use serde::{Deserialize, Serialize};
use std::{collections::BTreeMap, str::FromStr};

#[derive(Debug, Default, Deserialize)]
pub struct Assertion {
    pub order: bool,
    pub qty: bool,
    pub filled: bool,
    pub effect: String,
}
#[derive(Debug, Default, Deserialize)]
pub struct Contract {
    pub version: u32,
    pub operator_assertions: BTreeMap<String, Assertion>,
}
/// Internal validated evidence, not a browser-controlled authorization claim.
#[derive(Debug, Default, Deserialize)]
#[serde(default)]
pub struct Resolution {
    pub operation_id: String,
    pub scope: String,
    pub actor: String,
    pub explicit: bool,
    pub verified: bool,
    pub evidence_ref: String,
    pub evidence_sha256: String,
    pub reason: String,
    pub at: String,
    pub assertion: String,
    pub order_no: String,
    pub quantity: String,
    pub filled: String,
}
#[derive(Debug, Default, Deserialize)]
#[serde(default)]
pub struct Input {
    pub operation_id: String,
    pub version: u32,
    pub operation: String,
    pub expected_scope: String,
    pub observed_scope: String,
    pub expected_order_no: String,
    pub order_no: String,
    pub read_ok: bool,
    pub complete: bool,
    pub stale: bool,
    pub conflicting: bool,
    pub candidates: i64,
    pub identity: String,
    pub state: String,
    pub ordered: String,
    pub filled: String,
    pub remaining: String,
    pub cancelled: String,
    pub cancel_confirmed: bool,
    pub mutation_confirmed: bool,
    pub stop_verified: bool,
    pub resolution: Option<Resolution>,
}
#[derive(Debug, PartialEq, Eq, Serialize, Deserialize)]
pub struct Decision {
    pub status: String,
    pub reason: String,
    pub order_state: String,
    pub ledger_effect: String,
}
fn result(status: &str, reason: &str, state: &str, effect: &str) -> Decision {
    Decision {
        status: status.into(),
        reason: reason.into(),
        order_state: state.into(),
        ledger_effect: effect.into(),
    }
}
fn quantity(s: &str) -> Option<Decimal> {
    let parts: Vec<_> = s.split('.').collect();
    if s.len() > 64
        || parts.len() > 2
        || parts
            .iter()
            .any(|p| p.is_empty() || !p.bytes().all(|c| c.is_ascii_digit()))
        || (parts.len() == 2 && parts[1].len() > 9)
    {
        return None;
    }
    let integer = parts[0].trim_start_matches('0');
    if integer.len() > 18 {
        return None;
    }
    let integer = if integer.is_empty() { "0" } else { integer };
    let canonical = if parts.len() == 2 {
        format!("{integer}.{}", parts[1])
    } else {
        integer.into()
    };
    Decimal::from_str(&canonical).ok()
}
/// The sole Rust decision function. Effects must be applied by the ledger owner;
/// operator closure never releases intent reservations or permits a resend.
pub fn decide(c: &Contract, i: &Input) -> Decision {
    let unknown = |reason| result("unresolved", reason, "unknown", "none");
    if c.version != 1 || i.version != c.version {
        return unknown("contract_version");
    }
    if !matches!(
        i.operation.as_str(),
        "new" | "replace" | "cancel" | "stop_new" | "stop_cancel" | "orphan_cancel"
    ) {
        return unknown("operation");
    }
    if i.conflicting {
        return result("contradiction", "conflicting_evidence", "unknown", "reopen");
    }
    if let Some(r) = &i.resolution {
        let Some(a) = c.operator_assertions.get(&r.assertion) else {
            return unknown("operator_evidence_invalid");
        };
        let valid_at = r.at.len() == 20
            && r.at.ends_with('Z')
            && r.at.as_bytes().get(10) == Some(&b'T')
            && r.at.as_bytes().get(17..19).is_some_and(|s| s < b"60")
            && chrono::NaiveDateTime::parse_from_str(&r.at, "%Y-%m-%dT%H:%M:%SZ").is_ok();
        if a.effect.is_empty()
            || r.actor != "admin_session"
            || !r.explicit
            || !r.verified
            || r.evidence_ref.trim().is_empty()
            || r.reason.trim().is_empty()
            || r.evidence_sha256.len() != 64
            || !r
                .evidence_sha256
                .bytes()
                .all(|b| b.is_ascii_digit() || (b'a'..=b'f').contains(&b))
            || !valid_at
            || i.operation_id.is_empty()
            || r.operation_id != i.operation_id
            || i.expected_scope.is_empty()
            || r.scope != i.expected_scope
        {
            return unknown("operator_evidence_invalid");
        }
        if (a.order && r.order_no.trim().is_empty())
            || (a.qty && quantity(&r.quantity).is_none_or(|q| q <= Decimal::ZERO))
            || (a.filled && quantity(&r.filled).is_none())
            || (!i.expected_order_no.is_empty()
                && !r.order_no.is_empty()
                && i.expected_order_no != r.order_no)
            || (r.assertion == "no_such_order_confirmed"
                && (!r.order_no.is_empty() || !r.quantity.is_empty() || !r.filled.is_empty()))
        {
            return unknown("operator_values_invalid");
        }
        return result(
            "operator_closed",
            &r.assertion,
            "operator_asserted",
            &a.effect,
        );
    }
    if !i.read_ok || i.stale {
        return unknown("read_unverified");
    }
    if i.expected_scope.is_empty() || i.expected_scope != i.observed_scope {
        return unknown("scope_mismatch");
    }
    if !i.complete {
        return unknown("coverage_incomplete");
    }
    if i.candidates == 0 {
        return unknown("no_matching_evidence");
    }
    if i.candidates != 1 {
        return unknown("ambiguous");
    }
    if i.identity != "order_number"
        || i.expected_order_no.is_empty()
        || i.order_no != i.expected_order_no
    {
        return unknown("identity_unproven");
    }
    if i.operation == "stop_new" && !i.stop_verified {
        return unknown("stop_type_unverified");
    }
    if i.operation == "replace" && !i.mutation_confirmed {
        return unknown("mutation_unproven");
    }
    let (Some(ordered), Some(filled), Some(remaining)) = (
        quantity(&i.ordered),
        quantity(&i.filled),
        quantity(&i.remaining),
    ) else {
        return unknown("quantity_unverified");
    };
    if ordered <= Decimal::ZERO || filled > ordered || remaining > ordered {
        return unknown("quantity_unverified");
    }
    let mut sum = filled + remaining;
    if !i.cancelled.is_empty() {
        let Some(cancelled) = quantity(&i.cancelled) else {
            return unknown("quantity_unverified");
        };
        sum += cancelled;
    }
    if sum > ordered {
        return result("contradiction", "quantity_conflict", "unknown", "reopen");
    }
    if i.state == "filled" && filled == ordered && remaining.is_zero() {
        return result(
            "confirmed",
            "broker_terminal",
            "filled",
            "apply_cumulative_fill",
        );
    }
    if i.state == "cancelled"
        && i.cancel_confirmed
        && remaining.is_zero()
        && filled < ordered
        && (i.cancelled.is_empty() || sum == ordered)
    {
        return result(
            "confirmed",
            "broker_terminal",
            "cancelled",
            "apply_cancel_with_fills",
        );
    }
    if i.state == "live" && sum == ordered && remaining > Decimal::ZERO {
        if matches!(
            i.operation.as_str(),
            "cancel" | "stop_cancel" | "orphan_cancel"
        ) {
            return unknown("mutation_unproven");
        }
        return result(
            "confirmed",
            "broker_live",
            "live",
            "bind_and_apply_cumulative_fill",
        );
    }
    unknown("terminal_unproven")
}

#[cfg(test)]
mod tests {
    use super::*;
    #[derive(Deserialize)]
    struct Case {
        id: String,
        input: Input,
        expected: Decision,
    }
    #[derive(Deserialize)]
    struct Table {
        cases: Vec<Case>,
    }
    #[test]
    fn shared_decision_table() {
        let raw = include_str!("../../contracts/order-reconcile-v1.json");
        let c: Contract = serde_json::from_str(raw).unwrap();
        let table: Table = serde_json::from_str(raw).unwrap();
        assert!(!table.cases.is_empty());
        for case in table.cases {
            assert_eq!(decide(&c, &case.input), case.expected, "{}", case.id);
        }
    }
}
