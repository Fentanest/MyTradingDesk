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
    #[serde(default)]
    pub quantity_semantics: String,
    #[serde(default)]
    pub filled_semantics: String,
}
#[derive(Debug, Default, Deserialize)]
pub struct Contract {
    pub version: u32,
    #[serde(default)]
    pub vocabulary: BTreeMap<String, String>,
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
    pub original_order_no: String,
    pub replacement_order_no: String,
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
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub original_order_no: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub active_order_no: String,
}
fn result(status: &str, reason: &str, state: &str, effect: &str) -> Decision {
    Decision {
        status: status.into(),
        reason: reason.into(),
        order_state: state.into(),
        ledger_effect: effect.into(),
        original_order_no: String::new(),
        active_order_no: String::new(),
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

const VOCABULARY_KEYS: &[&str] = &[
    "actor_admin_session",
    "assert_no_such",
    "effect_apply_cancel_with_fills",
    "effect_apply_cumulative_fill",
    "effect_bind_and_apply_cumulative_fill",
    "effect_bind_replacement_and_apply_cumulative_fill",
    "effect_close_keep_reservation",
    "effect_none",
    "effect_reopen",
    "identity_order_number",
    "op_cancel",
    "op_new",
    "op_orphan_cancel",
    "op_replace",
    "op_stop_cancel",
    "op_stop_new",
    "reason_ambiguous",
    "reason_broker_live",
    "reason_broker_replaced",
    "reason_broker_terminal",
    "reason_conflicting_evidence",
    "reason_contract_effect_mismatch",
    "reason_contract_version",
    "reason_coverage_incomplete",
    "reason_identity_unproven",
    "reason_mutation_unproven",
    "reason_no_matching_evidence",
    "reason_operation",
    "reason_operator_evidence_invalid",
    "reason_operator_values_invalid",
    "reason_quantity_conflict",
    "reason_quantity_unverified",
    "reason_read_unverified",
    "reason_replacement_unproven",
    "reason_scope_mismatch",
    "reason_stop_type_unverified",
    "reason_terminal_unproven",
    "state_cancelled",
    "state_filled",
    "state_live",
    "state_operator_asserted",
    "state_replaced",
    "state_unknown",
    "status_confirmed",
    "status_contradiction",
    "status_operator_closed",
    "status_unresolved",
];
fn vocabulary_ready(v: &BTreeMap<String, String>) -> bool {
    v.len() == VOCABULARY_KEYS.len()
        && VOCABULARY_KEYS
            .iter()
            .all(|k| v.get(*k).is_some_and(|s| !s.is_empty()))
}

/// The sole Rust decision function. Effects must be applied by the ledger owner;
/// operator closure never releases intent reservations or permits a resend.
pub fn decide(c: &Contract, i: &Input) -> Decision {
    if c.version != 1 || i.version != c.version {
        return result("unresolved", "contract_version", "unknown", "none");
    }
    if !vocabulary_ready(&c.vocabulary) {
        return result("unresolved", "contract_vocabulary", "unknown", "none");
    }
    let v = &c.vocabulary;
    let unknown = |reason: &str| {
        result(
            v["status_unresolved"].as_str(),
            reason,
            v["state_unknown"].as_str(),
            v["effect_none"].as_str(),
        )
    };
    if ![
        "op_new",
        "op_replace",
        "op_cancel",
        "op_stop_new",
        "op_stop_cancel",
        "op_orphan_cancel",
    ]
    .iter()
    .any(|k| i.operation == v[*k])
    {
        return unknown(v["reason_operation"].as_str());
    }
    if i.conflicting {
        return result(
            v["status_contradiction"].as_str(),
            v["reason_conflicting_evidence"].as_str(),
            v["state_unknown"].as_str(),
            v["effect_reopen"].as_str(),
        );
    }
    if let Some(r) = &i.resolution {
        let Some(a) = c.operator_assertions.get(&r.assertion) else {
            return unknown(v["reason_operator_evidence_invalid"].as_str());
        };
        let valid_at = r.at.len() == 20
            && r.at.ends_with('Z')
            && r.at.as_bytes().get(10) == Some(&b'T')
            && r.at.as_bytes().get(17..19).is_some_and(|s| s < b"60")
            && chrono::NaiveDateTime::parse_from_str(&r.at, "%Y-%m-%dT%H:%M:%SZ").is_ok();
        if a.effect.is_empty()
            || r.actor != v["actor_admin_session"].as_str()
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
            return unknown(v["reason_operator_evidence_invalid"].as_str());
        }
        if r.assertion == v["assert_no_such"].as_str() && a.effect != "close_keep_reservation" {
            return unknown(v["reason_contract_effect_mismatch"].as_str());
        }
        if (a.order && r.order_no.trim().is_empty())
            || (a.qty && quantity(&r.quantity).is_none_or(|q| q <= Decimal::ZERO))
            || (a.filled && quantity(&r.filled).is_none())
            || (!i.expected_order_no.is_empty()
                && !r.order_no.is_empty()
                && i.expected_order_no != r.order_no)
            || (r.assertion == v["assert_no_such"].as_str()
                && (!r.order_no.is_empty() || !r.quantity.is_empty() || !r.filled.is_empty()))
        {
            return unknown(v["reason_operator_values_invalid"].as_str());
        }
        return result(
            v["status_operator_closed"].as_str(),
            &r.assertion,
            v["state_operator_asserted"].as_str(),
            &a.effect,
        );
    }
    if !i.read_ok || i.stale {
        return unknown(v["reason_read_unverified"].as_str());
    }
    if i.expected_scope.is_empty() || i.expected_scope != i.observed_scope {
        return unknown(v["reason_scope_mismatch"].as_str());
    }
    if !i.complete {
        return unknown(v["reason_coverage_incomplete"].as_str());
    }
    if i.candidates == 0 {
        return unknown(v["reason_no_matching_evidence"].as_str());
    }
    if i.candidates != 1 {
        return unknown(v["reason_ambiguous"].as_str());
    }
    let replacement =
        i.operation == v["op_replace"].as_str() && i.state == v["state_replaced"].as_str();
    if i.identity != v["identity_order_number"].as_str() || i.expected_order_no.is_empty() {
        return unknown(v["reason_identity_unproven"].as_str());
    }
    if replacement {
        if i.original_order_no != i.expected_order_no
            || i.replacement_order_no.is_empty()
            || i.replacement_order_no == i.original_order_no
            || i.order_no != i.replacement_order_no
        {
            return unknown(v["reason_replacement_unproven"].as_str());
        }
    } else if i.order_no != i.expected_order_no {
        return unknown(v["reason_identity_unproven"].as_str());
    }
    if i.operation == v["op_stop_new"].as_str() && !i.stop_verified {
        return unknown(v["reason_stop_type_unverified"].as_str());
    }
    if i.operation == v["op_replace"].as_str() && !i.mutation_confirmed {
        return unknown(v["reason_mutation_unproven"].as_str());
    }
    let (Some(ordered), Some(filled), Some(remaining)) = (
        quantity(&i.ordered),
        quantity(&i.filled),
        quantity(&i.remaining),
    ) else {
        return unknown(v["reason_quantity_unverified"].as_str());
    };
    if ordered <= Decimal::ZERO || filled > ordered || remaining > ordered {
        return unknown(v["reason_quantity_unverified"].as_str());
    }
    let mut sum = filled + remaining;
    if !i.cancelled.is_empty() {
        let Some(cancelled) = quantity(&i.cancelled) else {
            return unknown(v["reason_quantity_unverified"].as_str());
        };
        sum += cancelled;
    }
    if sum > ordered {
        return result(
            v["status_contradiction"].as_str(),
            v["reason_quantity_conflict"].as_str(),
            v["state_unknown"].as_str(),
            v["effect_reopen"].as_str(),
        );
    }
    if replacement && sum == ordered {
        let mut d = result(
            v["status_confirmed"].as_str(),
            v["reason_broker_replaced"].as_str(),
            v["state_replaced"].as_str(),
            v["effect_bind_replacement_and_apply_cumulative_fill"].as_str(),
        );
        d.original_order_no = i.original_order_no.clone();
        d.active_order_no = i.replacement_order_no.clone();
        return d;
    }
    if i.state == v["state_filled"].as_str() && filled == ordered && remaining.is_zero() {
        return result(
            v["status_confirmed"].as_str(),
            v["reason_broker_terminal"].as_str(),
            v["state_filled"].as_str(),
            v["effect_apply_cumulative_fill"].as_str(),
        );
    }
    if i.state == v["state_cancelled"].as_str()
        && i.cancel_confirmed
        && remaining.is_zero()
        && filled < ordered
        && (i.cancelled.is_empty() || sum == ordered)
    {
        return result(
            v["status_confirmed"].as_str(),
            v["reason_broker_terminal"].as_str(),
            v["state_cancelled"].as_str(),
            v["effect_apply_cancel_with_fills"].as_str(),
        );
    }
    if i.state == v["state_live"].as_str() && sum == ordered && remaining > Decimal::ZERO {
        if ["op_cancel", "op_stop_cancel", "op_orphan_cancel"]
            .iter()
            .any(|k| i.operation == v[*k])
        {
            return unknown(v["reason_mutation_unproven"].as_str());
        }
        return result(
            v["status_confirmed"].as_str(),
            v["reason_broker_live"].as_str(),
            v["state_live"].as_str(),
            v["effect_bind_and_apply_cumulative_fill"].as_str(),
        );
    }
    unknown(v["reason_terminal_unproven"].as_str())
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
    fn closure_policy_literals() {
        let raw = include_str!("../../contracts/order-reconcile-v1.json");
        let mut c: Contract = serde_json::from_str(raw).unwrap();
        let i = Input {
            version: 1,
            operation: "new".into(),
            operation_id: "literal-guard".into(),
            expected_scope: "fixture-scope".into(),
            resolution: Some(Resolution {
                actor: "admin_session".into(),
                explicit: true,
                verified: true,
                operation_id: "literal-guard".into(),
                scope: "fixture-scope".into(),
                evidence_ref: "fixture-record".into(),
                evidence_sha256: "a".repeat(64),
                reason: "source reviewed".into(),
                at: "2026-11-13T03:00:00Z".into(),
                assertion: "no_such_order_confirmed".into(),
                ..Default::default()
            }),
            ..Default::default()
        };
        let d = decide(&c, &i);
        assert_eq!(d.status, "operator_closed");
        assert_eq!(d.ledger_effect, "close_keep_reservation");
        assert_eq!(
            c.vocabulary["effect_close_keep_reservation"],
            "close_keep_reservation"
        );
        c.operator_assertions
            .get_mut("no_such_order_confirmed")
            .unwrap()
            .effect = "release_reservation".into();
        let d = decide(&c, &i);
        assert_eq!(
            (
                d.status.as_str(),
                d.reason.as_str(),
                d.ledger_effect.as_str()
            ),
            ("unresolved", "contract_effect_mismatch", "none")
        );
    }
    #[test]
    fn missing_vocabulary_fails_closed() {
        let c = Contract {
            version: 1,
            ..Default::default()
        };
        let i = Input {
            version: 1,
            ..Default::default()
        };
        let d = decide(&c, &i);
        assert_eq!(
            (d.status.as_str(), d.reason.as_str()),
            ("unresolved", "contract_vocabulary")
        );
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
