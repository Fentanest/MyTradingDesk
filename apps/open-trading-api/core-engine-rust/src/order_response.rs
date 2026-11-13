//! One semantic order-response decision in Rust. Provider adaptation is driven
//! by the same contract and vectors as order-guard-go, with no broker branches.
use serde::{Deserialize, Serialize};
use serde_json::Value;
use std::sync::OnceLock;

pub(crate) const ACCEPTED: &str = "accepted";
pub(crate) const REJECTED: &str = "rejected";
pub(crate) const UNKNOWN: &str = "outcome_unknown";

#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
pub(crate) struct Decision {
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub category: String,
    pub version: u32,
    pub outcome: String,
    pub reason: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub order_id: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub received_order_id: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub code: String,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub message: String,
}
#[derive(Default)]
pub(crate) struct Input {
    pub http_status: u16,
    pub identifier_expected: bool,
    pub category: String,
    pub available: bool,
    pub complete: bool,
    pub conflicting: bool,
    pub success: bool,
    pub failure: bool,
    pub rejection_confirmed: bool,
    pub identifier_provided: bool,
    pub identifier_valid: bool,
    pub identifier: String,
    pub code: String,
    pub message: String,
}

// This is the only semantic order-response decision in Rust.
pub(crate) fn decide(input: Input) -> Decision {
    let mut d = Decision {
        category: input.category,
        version: 1,
        outcome: UNKNOWN.into(),
        reason: "response_unproven".into(),
        order_id: String::new(),
        received_order_id: input.identifier,
        code: input.code,
        message: String::new(),
    };
    if !input.available {
        d.reason = "response_contract_unavailable".into();
        return d;
    }
    if !input.complete {
        d.reason = "response_incomplete".into();
        return d;
    }
    if input.conflicting
        || (input.failure && input.identifier_provided)
        || (input.success && input.failure)
    {
        d.reason = "response_contradiction".into();
        return d;
    }
    if input.success && input.identifier_expected && !input.identifier_valid {
        d.reason = "response_success_without_valid_identifier".into();
        return d;
    }
    if input.identifier_valid {
        d.outcome = ACCEPTED.into();
        d.reason = "broker_identifier_received".into();
        d.order_id = d.received_order_id.clone();
        return d;
    }
    if input.success && !input.identifier_expected && (200..300).contains(&input.http_status) {
        d.outcome = ACCEPTED.into();
        d.reason = "broker_success_without_declared_identifier".into();
        return d;
    }
    if input.rejection_confirmed {
        d.outcome = REJECTED.into();
        d.reason = "broker_rejected".into();
    }
    d
}

#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct Identifier {
    paths: Vec<Vec<String>>,
    format: String,
    min_length: usize,
    max_length: usize,
    json_types: Vec<String>,
}
#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct Code {
    path: Vec<String>,
    #[serde(rename = "type")]
    kind: String,
    success: Vec<String>,
    reject: Vec<String>,
    other_is_failure: bool,
    #[serde(default)]
    max_length: usize,
}
#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct Detail {
    path: Vec<String>,
    values: Vec<String>,
    statuses: Vec<u16>,
}
#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct Profile {
    identifier_declared: bool,
    code_categories: std::collections::HashMap<String, String>,
    name: String,
    provider: String,
    paths: Vec<String>,
    trs: Vec<String>,
    identifier: Identifier,
    codes: Vec<Code>,
    display_code_path: Vec<String>,
    message_paths: Vec<Vec<String>>,
    known_http_rejections: Vec<u16>,
    detail_failures: Vec<Detail>,
    sources: Vec<String>,
    #[serde(default)]
    exclusive_fields: Vec<String>,
}
#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub(crate) struct Contract {
    version: u32,
    profiles: Vec<Profile>,
    rules: Vec<String>,
    failure_statuses: Vec<u16>,
}
impl Contract {
    pub(crate) fn parse(raw: &[u8]) -> anyhow::Result<Self> {
        crate::n18_order_guard::strict_json(raw)?;
        let c: Self = serde_json::from_slice(raw)?;
        anyhow::ensure!(
            c.version == 1 && !c.profiles.is_empty(),
            "unsupported order response contract"
        );
        for p in &c.profiles {
            anyhow::ensure!(
                !p.name.is_empty()
                    && !p.provider.is_empty()
                    && !(p.paths.is_empty() && p.trs.is_empty())
                    && p.identifier.min_length >= 1
                    && (p.identifier.max_length == 0
                        || p.identifier.max_length >= p.identifier.min_length),
                "invalid order response profile"
            );
        }
        Ok(c)
    }
    pub(crate) fn adapt(
        &self,
        provider: &str,
        path: &str,
        tr: &str,
        status: u16,
        raw: &[u8],
        complete: bool,
    ) -> Input {
        let mut input = Input {
            complete,
            http_status: status,
            ..Default::default()
        };
        if self.version != 1 {
            return input;
        }
        let Some(p) = self.profiles.iter().find(|p| {
            p.provider == provider
                && (p.trs.iter().any(|s| s == tr) || p.paths.iter().any(|s| path_matches(s, path)))
        }) else {
            return input;
        };
        input.available = true;
        input.identifier_expected = p.identifier_declared;
        let body = crate::n18_order_guard::strict_json(raw).unwrap_or(Value::Null);
        if let Some(m) = body.as_object() {
            input.conflicting = p
                .exclusive_fields
                .iter()
                .filter(|k| m.contains_key(k.as_str()))
                .count()
                > 1;
        }
        let mut first = true;
        for field in &p.identifier.paths {
            let (id, provided, valid) = identifier(value(&body, field, tr), &p.identifier);
            if !provided {
                continue;
            }
            if first {
                input.identifier = id;
                input.identifier_provided = true;
                input.identifier_valid = valid;
                first = false;
            } else if id != input.identifier {
                input.identifier_valid = false;
                input.conflicting = true;
            }
        }
        for rule in &p.codes {
            let Some(code) = code_value(value(&body, &rule.path, tr), &rule.kind, rule.max_length)
            else {
                continue;
            };
            let success = rule.success.contains(&code);
            let failure = rule.reject.contains(&code) || (rule.other_is_failure && !success);
            input.success |= success;
            input.failure |= failure;
            input.rejection_confirmed |= failure && self.failure_statuses.contains(&status);
        }
        for rule in &p.detail_failures {
            let v = value(&body, &rule.path, tr);
            let Some(code) = code_value(v, "string", 0).or_else(|| code_value(v, "integer", 0))
            else {
                continue;
            };
            if rule.values.contains(&code) {
                input.failure = true;
                input.rejection_confirmed |= rule.statuses.contains(&status);
            }
        }
        if p.known_http_rejections.contains(&status) {
            input.failure = true;
            input.rejection_confirmed = true;
        }
        let display = value(&body, &p.display_code_path, tr);
        input.code = code_value(display, "string", 0)
            .or_else(|| code_value(display, "integer", 0))
            .unwrap_or_default();
        input.category = p
            .code_categories
            .get(&input.code)
            .cloned()
            .unwrap_or_default();
        for field in &p.message_paths {
            if let Some(s) = value(&body, field, tr).as_str().filter(|s| !s.is_empty()) {
                input.message = s.into();
                break;
            }
        }
        input
    }
}
fn value<'a>(body: &'a Value, path: &[String], tr: &str) -> &'a Value {
    let mut current = body;
    for key in path {
        current = current.get(key.replace("{tr}", tr)).unwrap_or(&Value::Null);
    }
    current
}
fn path_matches(pattern: &str, path: &str) -> bool {
    let a: Vec<_> = pattern.split('/').collect();
    let b: Vec<_> = path.split('/').collect();
    a.len() == b.len()
        && a.iter().zip(b).all(|(x, y)| {
            if x.starts_with('{') && x.ends_with('}') {
                !y.is_empty()
            } else {
                *x == y
            }
        })
}
fn code_value(v: &Value, kind: &str, max: usize) -> Option<String> {
    match kind {
        "string" => v
            .as_str()
            .filter(|s| !s.is_empty() && *s == s.trim() && (max == 0 || s.len() <= max))
            .map(String::from),
        "integer" => v
            .as_number()
            .and_then(|n| n.to_string().parse::<i32>().ok())
            .map(|n| n.to_string()),
        _ => None,
    }
}
fn identifier(v: &Value, spec: &Identifier) -> (String, bool, bool) {
    let (text, kind) = match v {
        Value::Null => return (String::new(), false, false),
        Value::String(s) => (s.clone(), "string"),
        Value::Number(n) => (n.to_string(), "number"),
        _ => return (String::new(), true, false),
    };
    let provided = !text.trim().is_empty() && !text.trim_matches('0').is_empty();
    let mut valid = provided
        && spec.json_types.iter().any(|t| t == kind)
        && text == text.trim()
        && text.len() >= spec.min_length
        && (spec.max_length == 0 || text.len() <= spec.max_length);
    if spec.format == "decimal" {
        valid &= text.bytes().all(|b| b.is_ascii_digit());
    } else if spec.format != "string" {
        valid = false;
    }
    (text, provided, valid)
}
fn contract() -> Option<&'static Contract> {
    static CONTRACT: OnceLock<Option<Contract>> = OnceLock::new();
    CONTRACT
        .get_or_init(|| {
            Contract::parse(include_bytes!(
                "../../contracts/order-response-contract.json"
            ))
            .ok()
        })
        .as_ref()
}
pub(crate) fn classify(
    provider: &str,
    path: &str,
    tr: &str,
    status: u16,
    raw: &[u8],
    complete: bool,
) -> Decision {
    decide(
        contract()
            .map(|c| c.adapt(provider, path, tr, status, raw, complete))
            .unwrap_or_default(),
    )
}

#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn shared_order_response_contract_vectors() {
        let contract = Contract::parse(include_bytes!(
            "../../contracts/order-response-contract.json"
        ))
        .unwrap();
        let table: Value = serde_json::from_slice(include_bytes!(
            "../../contracts/fixtures/order-response-outcomes.json"
        ))
        .unwrap();
        let cases = table["cases"].as_array().unwrap();
        assert!(cases.len() >= 81);
        for c in cases {
            let result = decide(contract.adapt(
                c["provider"].as_str().unwrap(),
                c["path"].as_str().unwrap(),
                c["tr"].as_str().unwrap(),
                c["status"].as_u64().unwrap() as u16,
                c["body"].as_str().unwrap().as_bytes(),
                c["complete"].as_bool().unwrap(),
            ));
            assert_eq!(
                result.outcome,
                c["expected"].as_str().unwrap(),
                "{}: {:?}",
                c["id"],
                result
            );
            if let Some(id) = c["preserve_id"].as_str() {
                assert_eq!(result.received_order_id, id, "{}", c["id"]);
            }
        }
    }
}

#[derive(Debug)]
pub(crate) struct ResponseError {
    pub decision: Decision,
}
impl std::fmt::Display for ResponseError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        write!(f, "order response: {}", self.decision.reason)
    }
}
impl std::error::Error for ResponseError {}
impl Decision {
    pub(crate) fn supported(&self) -> bool {
        self.version == 1 && [ACCEPTED, REJECTED, UNKNOWN].contains(&self.outcome.as_str())
    }
    pub(crate) fn unproven(&self) -> Self {
        decide(Input {
            available: true,
            complete: false,
            identifier: self.received_order_id.clone(),
            category: self.category.clone(),
            code: self.code.clone(),
            message: self.message.clone(),
            ..Default::default()
        })
    }
    pub(crate) fn error_json(&self) -> Value {
        let rejected = self.outcome == REJECTED;
        let message = if rejected {
            match self.category.as_str() {
                "quota" => "증권사가 거절함(호출 한도)",
                "token_invalid" => "증권사가 거절함(토큰 무효)",
                _ => "증권사가 주문을 거절했습니다",
            }
        } else {
            "주문 결과를 확인하지 못했습니다 · 주문 내역과 대사해 주세요."
        };
        let mut v = serde_json::json!({"status":"error","sent":if rejected{Some(true)}else{None},"outcome":self.outcome,"error_code":if rejected{"upstream_rejected"}else{"result_indeterminate"},"code":self.reason,"broker_code":self.code,"msg_cd":self.code,"message":message,"retryable":false,"order_response":self});
        if !rejected && !self.received_order_id.is_empty() {
            v["received_order_id"] = self.received_order_id.clone().into();
        }
        v
    }
}
impl ResponseError {
    pub(crate) fn json(&self) -> Value {
        self.decision.error_json()
    }
}

pub(crate) fn check_contract() -> anyhow::Result<()> {
    Contract::parse(include_bytes!(
        "../../contracts/order-response-contract.json"
    ))?;
    Ok(())
}
