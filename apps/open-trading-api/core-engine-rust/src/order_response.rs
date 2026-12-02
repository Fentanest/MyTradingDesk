//! One semantic order-response decision in Rust. Provider adaptation is driven
//! by the same contract and vectors as order-guard-go, with no broker branches.
use serde::{Deserialize, Serialize};
use serde_json::Value;
use std::sync::OnceLock;

pub(crate) const ACCEPTED: &str = "accepted";
pub(crate) const REJECTED: &str = "rejected";
pub(crate) const UNKNOWN: &str = "outcome_unknown";

// Response envelopes may contain documented case aliases in the preserved raw
// broker body. Parsing preserves those keys and rejects exact duplicates;
// only classify/decide establishes acceptance, rejection, or uncertainty.
// Control requests must continue to use n18_order_guard::strict_json.
pub(crate) fn read_wire_value(raw: &[u8]) -> anyhow::Result<Value> {
    crate::n18_order_guard::strict_response_json(raw)
}

#[derive(Clone, Debug, Serialize, Deserialize, PartialEq, Eq)]
pub(crate) struct Decision {
    #[serde(
        default,
        skip_serializing_if = "std::ops::Not::not",
        rename = "received_order_id_redacted"
    )]
    pub identifier_redacted: bool,
    #[serde(default, skip_serializing_if = "std::ops::Not::not")]
    pub evidence_unavailable: bool,
    #[serde(
        default,
        skip_serializing_if = "std::ops::Not::not",
        rename = "received_order_id_valid"
    )]
    pub identifier_valid: bool,
    #[serde(
        default,
        skip_serializing_if = "std::ops::Not::not",
        rename = "invalid_order_id_received"
    )]
    pub invalid_identifier: bool,
    #[serde(default, skip_serializing_if = "String::is_empty")]
    pub evidence_ref: String,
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
    pub timeout_status: bool,
    pub undefined_result_code: bool,
    pub timeout_rejection_confirmed: bool,
    pub identifier_expected: bool,
    pub category: String,
    pub available: bool,
    pub complete: bool,
    pub conflicting: bool,
    pub success: bool,
    pub failure: bool,
    pub rejection_confirmed: bool,
    pub identifier_provided: bool,
    pub invalid_identifier: bool,
    pub identifier_valid: bool,
    pub identifier: String,
    pub code: String,
    pub message: String,
}

// This is the only semantic order-response decision in Rust.
pub(crate) fn decide(input: Input) -> Decision {
    let mut d = Decision {
        identifier_redacted: false,
        evidence_unavailable: false,
        identifier_valid: input.identifier_valid,
        invalid_identifier: input.invalid_identifier
            || input.identifier_provided && !input.identifier_valid,
        evidence_ref: String::new(),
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
        || (input.undefined_result_code && input.identifier_provided)
        || (input.failure && input.identifier_provided)
        || (input.success && input.failure)
    {
        d.reason = "response_contradiction".into();
        return d;
    }
    if input.undefined_result_code {
        d.reason = "response_result_code_undefined".into();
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
    if input.timeout_status && !input.timeout_rejection_confirmed {
        d.reason = "response_timeout_unproven".into();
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
struct TimeoutException {
    provider: String,
    status: u16,
    code_path: Vec<String>,
    code: String,
    sources: Vec<String>,
}
#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
pub(crate) struct Contract {
    timeout_statuses: Vec<u16>,
    timeout_rejection_exceptions: Vec<TimeoutException>,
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
                !(p.name.is_empty()
                    || p.provider.is_empty()
                    || (p.paths.is_empty() && p.trs.is_empty())
                    || p.identifier.min_length < 1)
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
        input.timeout_status = self.timeout_statuses.contains(&status);
        input.identifier_expected = p.identifier_declared;
        let body = read_wire_value(raw).unwrap_or(Value::Null);
        let allowed: Vec<Vec<String>> = p
            .identifier
            .paths
            .iter()
            .map(|path| path.iter().map(|key| key.replace("{tr}", tr)).collect())
            .collect();
        input.conflicting = aliases_conflict(&body, &[], &allowed);
        if let Some(m) = body.as_object() {
            input.conflicting |= p
                .exclusive_fields
                .iter()
                .filter(|k| m.contains_key(k.as_str()))
                .count()
                > 1;
        }
        let mut first = true;
        let mut observed_candidate: Option<&Value> = None;
        for field in &p.identifier.paths {
            let present = value_present(&body, field, tr);
            if let Some(candidate) = present {
                if observed_candidate.is_some_and(|old| old != candidate) {
                    input.conflicting = true;
                }
                if observed_candidate.is_none() {
                    observed_candidate = Some(candidate);
                }
            }
            let candidate = present.unwrap_or(&Value::Null);
            let (id, provided, valid) = identifier(candidate, &p.identifier);
            input.invalid_identifier |= !candidate.is_null() && !valid;
            if !provided {
                continue;
            }
            if first || !input.identifier_valid && valid {
                input.identifier = id;
                input.identifier_provided = true;
                input.identifier_valid = valid;
                first = false;
            } else if id != input.identifier {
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
            input.undefined_result_code |= !success && !failure;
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
        for exception in &self.timeout_rejection_exceptions {
            if exception.provider == provider && exception.status == status {
                input.timeout_rejection_confirmed |=
                    code_value(value(&body, &exception.code_path, tr), "string", 0)
                        .is_some_and(|code| code == exception.code);
            }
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
fn aliases_conflict(body: &Value, prefix: &[String], allowed: &[Vec<String>]) -> bool {
    match body {
        Value::Object(fields) => {
            let mut seen = std::collections::HashMap::new();
            for (key, child) in fields {
                let mut path = prefix.to_vec();
                path.push(key.clone());
                if let Some(old) = seen.insert(key.to_lowercase(), key) {
                    let mut old_path = prefix.to_vec();
                    old_path.push(old.clone());
                    if !allowed.contains(&path) || !allowed.contains(&old_path) {
                        return true;
                    }
                }
                if aliases_conflict(child, &path, allowed) {
                    return true;
                }
            }
        }
        Value::Array(values) => {
            let mut path = prefix.to_vec();
            path.push("[]".into());
            if values.iter().any(|v| aliases_conflict(v, &path, allowed)) {
                return true;
            }
        }
        _ => {}
    }
    false
}
fn value<'a>(body: &'a Value, path: &[String], tr: &str) -> &'a Value {
    value_present(body, path, tr).unwrap_or(&Value::Null)
}
fn value_present<'a>(body: &'a Value, path: &[String], tr: &str) -> Option<&'a Value> {
    let mut current = body;
    for key in path {
        current = current.get(key.replace("{tr}", tr))?;
    }
    Some(current)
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
    let provided =
        !text.trim().is_empty() && (spec.format != "decimal" || !text.trim_matches('0').is_empty());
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
    .public_projection()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn kis_expired_token_keeps_timeout_unproven() {
        let raw = br#"{"rt_cd":"1","msg_cd":"EGW00123"}"#;
        let decision = classify(
            "kis",
            "/uapi/overseas-stock/v1/trading/order-rvsecncl",
            "TTTT1004U",
            504,
            raw,
            true,
        );
        assert_eq!(decision.outcome, UNKNOWN);
        assert_eq!(decision.category, "token_invalid");
        assert_eq!(decision.reason, "response_timeout_unproven");
    }

    #[test]
    fn response_envelope_reader_preserves_aliases_without_reclassifying() {
        let raw = br#"{"order_response":{"version":1,"outcome":"outcome_unknown","reason":"response_contradiction"},"kis":{"output":{"ODNO":"0000000001","odno":"0000000002"}}}"#;
        let envelope = read_wire_value(raw).unwrap();
        assert_eq!(envelope["kis"]["output"]["ODNO"], "0000000001");
        assert_eq!(envelope["kis"]["output"]["odno"], "0000000002");
        let decision: Decision = serde_json::from_value(envelope["order_response"].clone()).unwrap();
        assert!(decision.supported());
        assert_eq!(decision.outcome, UNKNOWN);
        assert!(crate::n18_order_guard::strict_json(raw).is_err());
        assert!(read_wire_value(br#"{"sent":false,"sent":true}"#).is_err());
        assert!(read_wire_value(br#"{"order_response":"#).is_err());
    }
    #[test]
    fn private_original_and_bounded_public_projection() {
        use std::os::unix::fs::PermissionsExt;
        let root = std::env::temp_dir().join(format!(
            "c1-response-{}",
            crate::n18_supervised::random_id().unwrap()
        ));
        crate::n18_supervised::private_dir(&root).unwrap();
        let raw =
            br#"{"rt_cd":"0","output":{"ODNO":"private-invalid-candidate"},"msg1":"private-body"}"#;
        let decision = classify(
            "kis",
            "/uapi/domestic-stock/v1/trading/order-cash",
            "TTTC0802U",
            200,
            raw,
            true,
        );
        assert_eq!(decision.outcome, UNKNOWN);
        let public = ResponseError::new(decision, raw.to_vec()).json_with_evidence(&root);
        let encoded = public.to_string();
        assert!(
            !encoded.contains("private-invalid-candidate") && !encoded.contains("private-body")
        );
        assert_eq!(public["sent"], Value::Null);
        assert_eq!(public["order_response"]["invalid_order_id_received"], true);
        let name = public["order_response"]["evidence_ref"]
            .as_str()
            .unwrap()
            .strip_prefix("core:")
            .unwrap();
        let file = root.join("order-response-private").join(name);
        assert_eq!(std::fs::read(&file).unwrap(), raw);
        assert_eq!(
            std::fs::metadata(&file).unwrap().permissions().mode() & 0o777,
            0o600
        );
        assert_eq!(
            std::fs::metadata(file.parent().unwrap())
                .unwrap()
                .permissions()
                .mode()
                & 0o777,
            0o700
        );
        let candidate = "X".repeat(16 << 10);
        let result = decide(Input {
            available: true,
            complete: true,
            identifier_valid: true,
            identifier_provided: true,
            identifier: candidate,
            ..Default::default()
        });
        assert_eq!(result.outcome, ACCEPTED); // projection bounds do not invent a broker ID format.
        let projected = result.public_projection();
        assert!(
            projected.order_id.is_empty()
                && projected.received_order_id.is_empty()
                && projected.identifier_redacted
        );
        let unproven = result.unproven();
        assert!(unproven.identifier_valid && unproven.order_id.is_empty());
        assert_eq!(unproven.outcome, UNKNOWN);
        std::fs::remove_file(&file).unwrap();
        std::fs::remove_dir(file.parent().unwrap()).unwrap();
        std::fs::remove_dir(root).unwrap();
    }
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
        assert_eq!(cases.len(), 146);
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

pub(crate) struct ResponseError {
    pub decision: Decision,
    raw: Vec<u8>,
}
impl std::fmt::Debug for ResponseError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.debug_struct("ResponseError")
            .field("decision", &self.decision.public_projection())
            .finish()
    }
}
impl std::fmt::Display for ResponseError {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        write!(f, "order response: {}", self.decision.reason)
    }
}
impl std::error::Error for ResponseError {}
impl Decision {
    pub(crate) fn public_projection(&self) -> Self {
        let mut d = self.clone();
        d.message.clear();
        if !d.identifier_valid || d.received_order_id.len() > 2048 {
            d.identifier_redacted |= d.invalid_identifier || !d.received_order_id.is_empty();
            d.received_order_id.clear();
        }
        if d.order_id.len() > 2048 {
            d.identifier_redacted = true;
            d.order_id.clear();
        }
        if d.code.len() > 2048 {
            d.code.clear();
        }
        d
    }
    pub(crate) fn supported(&self) -> bool {
        self.version == 1 && [ACCEPTED, REJECTED, UNKNOWN].contains(&self.outcome.as_str())
    }
    pub(crate) fn unproven(&self) -> Self {
        let mut d = self.clone();
        d.outcome = UNKNOWN.into();
        d.reason = "response_incomplete".into();
        d.order_id.clear();
        d
    }
    pub(crate) fn error_json(&self) -> Value {
        let projected = self.public_projection();
        let this = &projected;
        let rejected = this.outcome == REJECTED;
        let message = if rejected {
            match this.category.as_str() {
                "quota" => "증권사가 거절함(호출 한도)",
                "token_invalid" => "증권사가 거절함(토큰 무효)",
                _ => "증권사가 주문을 거절했습니다",
            }
        } else {
            "주문 결과를 확인하지 못했습니다 · 주문 내역과 대사해 주세요."
        };
        let mut v = serde_json::json!({"status":"error","sent":if rejected{Some(true)}else{None},"outcome":this.outcome,"error_code":if rejected{"upstream_rejected"}else{"result_indeterminate"},"code":this.reason,"broker_code":this.code,"msg_cd":this.code,"message":message,"retryable":false,"order_response":this});
        if !rejected && !this.received_order_id.is_empty() {
            v["received_order_id"] = this.received_order_id.clone().into();
        }
        v
    }
}
impl ResponseError {
    pub(crate) fn new(decision: Decision, raw: Vec<u8>) -> Self {
        Self { decision, raw }
    }
    // Original bytes are preserved outside the N18 attempt tree. The opaque
    // server-random reference names exactly one protected file, not a trace ID.
    pub(crate) fn json_with_evidence(&self, root: &std::path::Path) -> Value {
        let mut decision = self.decision.clone();
        if decision.outcome == UNKNOWN && decision.evidence_ref.is_empty() {
            let saved = (|| -> anyhow::Result<String> {
                anyhow::ensure!(self.raw.len() <= 8 << 20, "response evidence limit");
                let dir = root.join("order-response-private");
                crate::n18_supervised::private_dir(&dir)?;
                let identity = crate::n18_supervised::random_id()?;
                let name = format!("{identity}.bin");
                crate::n18_supervised::exclusive(&dir.join(&name), &self.raw)?;
                Ok(format!("core:{name}"))
            })();
            match saved {
                Ok(reference) => decision.evidence_ref = reference,
                Err(_) => decision.evidence_unavailable = true,
            }
        }
        decision.error_json()
    }
}

pub(crate) fn check_contract() -> anyhow::Result<()> {
    Contract::parse(include_bytes!(
        "../../contracts/order-response-contract.json"
    ))?;
    Ok(())
}
