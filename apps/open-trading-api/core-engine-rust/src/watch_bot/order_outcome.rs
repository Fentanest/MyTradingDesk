//! Consume the shared producer decision; never infer acceptance/rejection from
//! HTTP status, prose, raw broker fields, or an unvalidated identifier.
use crate::order_response::{self, Decision, ResponseError};
use serde_json::Value;
use std::path::Path;

#[derive(Debug)]
pub(super) enum Outcome {
    Accepted(Decision),
    Rejected(Decision),
    Unknown,
    NotSent,
}

fn unknown() -> Decision {
    order_response::decide(order_response::Input::default())
}

// These are the actual DTO locations: native KIS; gateway provider payloads;
// core execute/cancel; core proxy; and the common error envelope respectively.
fn decision(payload: &Value) -> Option<Decision> {
    let paths: &[&[&str]] = &[
        &["order_response"],
        &["_order_response"],
        &["kis", "_order_response"],
        &["kiwoom", "_order_response"],
        &["ls", "_order_response"],
        &["toss", "_order_response"],
        &["data", "_order_response"],
        &["kis_raw", "_order_response"],
    ];
    let mut found: Option<Decision> = None;
    for path in paths {
        let Some(value) = path.iter().try_fold(payload, |value, key| value.get(*key)) else {
            continue;
        };
        // The surrounding response may preserve broker case aliases, but
        // the producer's Decision is control JSON, always a named object.
        if !value.is_object() {
            return None;
        }
        let encoded = serde_json::to_vec(value).ok()?;
        let control = crate::n18_order_guard::strict_json(&encoded).ok()?;
        let current = serde_json::from_value::<Decision>(control).ok()?;
        if !current.supported() || found.as_ref().is_some_and(|previous| previous != &current) {
            return None;
        }
        found = Some(current);
    }
    found
}

// N18's explicit pre-send wire DTO, with bounded optional gateway envelope
// fields. Additional broker data/outcome claims are not a denial proof.
#[allow(dead_code)]
#[derive(serde::Deserialize)]
#[serde(deny_unknown_fields)]
struct WireDenial {
    sent: bool,
    blocked: bool,
    code: String,
    message: String,
    #[serde(default)]
    policy_revision: Option<String>,
    #[serde(default)]
    status: Option<WireDenialStatus>,
    #[serde(default)]
    phase: Option<WireDenialPhase>,
    #[serde(default)]
    trace_id: Option<String>,
    #[serde(default)]
    error_code: Option<String>,
    #[serde(default)]
    retryable: Option<bool>,
    #[serde(default)]
    hint: Option<String>,
}

#[derive(serde::Deserialize)]
#[serde(rename_all = "snake_case")]
enum WireDenialStatus {
    Error,
    Blocked,
}

#[derive(serde::Deserialize)]
#[serde(rename_all = "snake_case")]
enum WireDenialPhase {
    AdmissionRejected,
}

pub(super) fn denial_code(payload: &Value) -> Option<String> {
    let proof = serde_json::from_value::<WireDenial>(payload.clone()).ok()?;
    (!proof.sent && proof.blocked).then_some(proof.code)
}

pub(super) fn outcome(payload: &Value) -> Outcome {
    if !payload.is_object() {
        return Outcome::Unknown;
    }
    if let Some(d) = decision(payload) {
        return match d.outcome.as_str() {
            order_response::ACCEPTED => Outcome::Accepted(d),
            order_response::REJECTED => Outcome::Rejected(d),
            _ => Outcome::Unknown,
        };
    }
    // A structured pre-dispatch denial is a transport fact, not a broker
    // response decision. Missing/unknown evidence never becomes this variant.
    if denial_code(payload).is_some() {
        return Outcome::NotSent;
    }
    Outcome::Unknown
}

pub(super) fn error_outcome(error: &str) -> Outcome {
    crate::n18_order_guard::strict_json(error.as_bytes())
        .ok()
        .map(|value| outcome(&value))
        .unwrap_or(Outcome::Unknown)
}

pub(super) fn receive(root: &Path, raw: &[u8]) -> Result<Value, String> {
    let payload = order_response::read_wire_value(raw).ok();
    match payload.as_ref().map(outcome).unwrap_or(Outcome::Unknown) {
        Outcome::Accepted(_) => Ok(payload.unwrap()),
        Outcome::NotSent => Err(payload.unwrap().to_string()),
        Outcome::Rejected(d) => Err(d.error_json().to_string()),
        Outcome::Unknown => {
            let d = payload.as_ref().and_then(decision).unwrap_or_else(unknown);
            Err(ResponseError::new(d, raw.to_vec())
                .json_with_evidence(root)
                .to_string())
        }
    }
}

pub(super) fn accepted_order_id(payload: &Value) -> Option<String> {
    let Outcome::Accepted(d) = outcome(payload) else {
        return None;
    };
    // Validity is determined once by the shared contract at the producer.
    // In particular, a received candidate on an Unknown is never an order id.
    (d.identifier_valid && !d.invalid_identifier && !d.order_id.is_empty()).then_some(d.order_id)
}

pub(super) fn native(root: &Path, result: anyhow::Result<Value>) -> Result<Value, String> {
    let payload = result.map_err(|error| from_anyhow(root, error))?;
    receive(
        root,
        &serde_json::to_vec(&payload).map_err(|e| e.to_string())?,
    )
}

pub(super) fn from_anyhow(root: &Path, error: anyhow::Error) -> String {
    if let Some(response) = error.downcast_ref::<ResponseError>() {
        return response.json_with_evidence(root).to_string();
    }
    if error
        .downcast_ref::<crate::n18_order_guard::Denial>()
        .is_some_and(|d| !d.sent)
    {
        return crate::n18_order_guard::error_json(&error).to_string();
    }
    // An unstructured failure is incomplete, irrespective of its text.
    ResponseError::new(unknown(), Vec::new())
        .json_with_evidence(root)
        .to_string()
}

#[cfg(test)]
#[path = "order_outcome_tests.rs"]
mod tests;

pub(super) fn status(outcome: &Outcome) -> &'static str {
    match outcome {
        Outcome::NotSent => "not_sent",
        Outcome::Rejected(_) => "rejected",
        // An error path can never turn an acceptance candidate into a binding.
        _ => "submission_unknown",
    }
}
pub(super) fn message(outcome: &Outcome) -> &'static str {
    match outcome {
        Outcome::NotSent => "전송 안 됨 · 새 평가에서 다시 판단합니다",
        Outcome::Rejected(_) => "증권사 거절 · 이 시도는 종결하고 다음 평가에서 다시 판단합니다",
        _ => "접수 여부 미확인 · 주문 내역을 확인할 때까지 다시 보내지 않습니다",
    }
}

#[cfg(test)]
pub(super) fn fixture_accepted(provider: &str, tr: &str, raw: &[u8]) -> Value {
    let d = order_response::classify(provider, "", tr, 200, raw, true);
    assert_eq!(d.outcome, order_response::ACCEPTED);
    serde_json::json!({provider:{"_order_response":d}})
}

/// Portfolio attempt accounting follows the same decision. Pre-send denials
/// are not broker failures and do not consume a rejection-rate sample.
pub(super) fn attempt_status(outcome: &Outcome) -> Option<&'static str> {
    match outcome {
        Outcome::NotSent => None,
        Outcome::Rejected(_) => Some("rejected"),
        _ => Some("unknown"),
    }
}
