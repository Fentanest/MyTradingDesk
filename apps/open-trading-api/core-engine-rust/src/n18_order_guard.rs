//! N18 admission is separate from calendar I/O. Physical sends require an
//! immutable execution window from the calendar-owning admission boundary.
//! Every send obtains a fresh UTC instant after hashkey/rate waits. A request
//! timestamp, venue override, origin string or unregistered raw URL is not a
//! permit. Verified cancellations keep their risk-reducing exemption.
use anyhow::{bail, Result};
use chrono::{DateTime, Utc};
use serde::{Deserialize, Serialize};
use serde_json::{json, Value};
use sha2::{Digest, Sha256};
use std::{collections::HashSet, path::PathBuf, sync::OnceLock};

#[cfg(test)]
#[path = "n18_order_guard_tests.rs"]
mod tests;

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(crate) enum Operation {
    New,
    Revise,
    Cancel,
    Reserve,
}

#[derive(Clone, Copy, Debug, Default, Serialize, Deserialize, PartialEq, Eq)]
pub(crate) struct ExecutionWindow {
    pub start_utc: i64,
    pub end_utc: i64,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub input_valid_until_utc: Option<i64>,
    #[serde(default, skip_serializing_if = "Option::is_none")]
    pub input_validity_reason: Option<InputValidityReason>,
}
#[derive(Clone, Copy, Debug, Serialize, Deserialize, PartialEq, Eq)]
#[serde(rename_all = "snake_case")]
pub(crate) enum InputValidityReason {
    DecisionInput,
    DependentStopCancel,
    StopRestore,
}

pub(crate) fn session_denial(ended: bool) -> anyhow::Error {
    Denial {
        code: if ended {
            "order_session_ended"
        } else {
            "order_session_unavailable"
        }
        .into(),
        message: if ended {
            "전송 안 됨(세션 종료)"
        } else {
            "주문 세션을 확인할 수 없어 전송하지 않았습니다"
        }
        .into(),
        policy_revision: policy().revision.clone(),
        sent: false,
    }
    .into()
}

impl ExecutionWindow {
    pub(crate) fn new(start_utc: i64, end_utc: i64) -> Self {
        Self {
            start_utc,
            end_utc,
            ..Default::default()
        }
    }
    pub(crate) fn with_input_validity(mut self, until: i64) -> Self {
        if self.input_valid_until_utc.is_none_or(|old| until < old) {
            self.input_valid_until_utc = Some(until);
            self.input_validity_reason = Some(InputValidityReason::DecisionInput)
        }
        self
    }
    pub(crate) fn dependent_stop_cancel(until: i64) -> Self {
        Self {
            input_valid_until_utc: Some(until),
            input_validity_reason: Some(InputValidityReason::DependentStopCancel),
            ..Default::default()
        }
    }
    pub(crate) fn for_stop_restore(mut self) -> Self {
        self.input_validity_reason = Some(InputValidityReason::StopRestore);
        self
    }
    pub(crate) fn check(&self, now: DateTime<Utc>) -> Result<()> {
        if self.start_utc <= 0 || self.end_utc <= self.start_utc {
            return Err(session_denial(false));
        }
        match (self.input_validity_reason, self.input_valid_until_utc) {
            (None | Some(InputValidityReason::StopRestore), None) => {}
            (Some(InputValidityReason::DecisionInput), Some(end)) if end > 0 => {}
            _ => return Err(input_denial(false)),
        }
        if self
            .input_valid_until_utc
            .is_some_and(|end| end < self.end_utc && now.timestamp() >= end)
        {
            return Err(input_denial(true));
        }
        if now.timestamp() < self.start_utc || now.timestamp() >= self.end_utc {
            return Err(session_denial(true));
        }
        Ok(())
    }
    pub(crate) fn check_input(&self, now: DateTime<Utc>) -> Result<()> {
        if self.input_valid_until_utc.is_none() && self.input_validity_reason.is_none() {
            return Ok(());
        }
        if self.input_valid_until_utc.is_none_or(|end| end <= 0)
            || !matches!(self.input_validity_reason, Some(InputValidityReason::DecisionInput | InputValidityReason::DependentStopCancel))
        {
            return Err(input_denial(false));
        }
        if self
            .input_valid_until_utc
            .is_some_and(|end| now.timestamp() >= end)
        {
            return Err(input_denial(true));
        }
        Ok(())
    }
    pub(crate) fn expiry_code(&self, now: DateTime<Utc>) -> Option<&'static str> {
        let end = self
            .input_valid_until_utc
            .map_or(self.end_utc, |v| v.min(self.end_utc));
        if now.timestamp() < end {
            return None;
        }
        let error = self.check(now).err()?;
        match error.downcast_ref::<Denial>()?.code.as_str() {
            "order_input_expired" => Some("order_input_expired"),
            "order_session_ended" => Some("order_session_ended"),
            _ => None,
        }
    }
}
pub(crate) fn input_denial(expired: bool) -> anyhow::Error {
    Denial {
        code: if expired {
            "order_input_expired"
        } else {
            "order_input_unavailable"
        }
        .into(),
        message: if expired {
            "전송 안 됨(판정 입력 만료)"
        } else {
            "주문 판정 입력의 유효 시각을 확인할 수 없어 전송하지 않았습니다"
        }
        .into(),
        policy_revision: policy().revision.clone(),
        sent: false,
    }
    .into()
}

// Only these already registered products lack a stock-session acceptance
// contract. New tuples default to a required window and fail closed without it.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub(crate) enum WindowRequirement {
    Required,
    Cancel,
    Undefined(&'static str),
}
pub(crate) fn window_requirement(path: &str, tr: &str, body: &Value) -> Result<WindowRequirement> {
    let (_, op) = classify(path, tr, body)?;
    if op == Operation::Cancel {
        return Ok(WindowRequirement::Cancel);
    }
    let reason = match (path, tr) {
        ("/uapi/domestic-stock/v1/trading/order-resv", "CTSC0008U")
        | ("/uapi/domestic-stock/v1/trading/order-resv-rvsecncl", "CTSC0013U") => {
            Some("domestic_stock_reservation")
        }
        ("/uapi/overseas-stock/v1/trading/order-resv", "TTTS3013U") => {
            Some("overseas_stock_reservation")
        }
        (
            "/uapi/overseas-stock/v1/trading/order",
            "TTTS1002U" | "TTTS1001U" | "TTTS0202U" | "TTTS1005U" | "TTTS0305U" | "TTTS0304U"
            | "TTTS0308U" | "TTTS0307U" | "TTTS0311U" | "TTTS0310U",
        ) => Some("non_us_stock_session"),
        ("/uapi/domestic-futureoption/v1/trading/order", "TTTO1101U" | "STTN1101U")
        | ("/uapi/domestic-futureoption/v1/trading/order-rvsecncl", "TTTO1103U" | "TTTN1103U") => {
            Some("domestic_futureoption")
        }
        ("/uapi/overseas-futureoption/v1/trading/order", "OTFM3001U")
        | ("/uapi/overseas-futureoption/v1/trading/order-rvsecncl", "OTFM3002U" | "OTFM3003U") => {
            Some("overseas_futureoption_including_market_conversion")
        }
        ("/uapi/domestic-bond/v1/trading/buy", "TTTC0952U")
        | ("/uapi/domestic-bond/v1/trading/sell", "TTTC0958U")
        | ("/uapi/domestic-bond/v1/trading/order-rvsecncl", "TTTC0953U") => Some("domestic_bond"),
        _ => None,
    };
    Ok(reason
        .map(WindowRequirement::Undefined)
        .unwrap_or(WindowRequirement::Required))
}
pub(crate) fn check_wire_window(
    path: &str,
    tr: &str,
    body: &Value,
    now: DateTime<Utc>,
    window: Option<ExecutionWindow>,
) -> Result<()> {
    match window_requirement(path, tr, body)? {
        WindowRequirement::Cancel => {
            if let Some(window) = window.filter(|w| w.input_validity_reason == Some(InputValidityReason::DependentStopCancel)) {
                if path != "/uapi/domestic-stock/v1/trading/order-rvsecncl" || tr != "TTTC0013U"
                    || body["ORD_DVSN"] != "22" || window.input_valid_until_utc.is_none_or(|until| until <= 0)
                {
                    return Err(input_denial(false));
                }
                window.check_input(now)?;
            }
            Ok(())
        },
        WindowRequirement::Undefined(reason) => {
            tracing::info!(path, tr, reason, "세션 창 미정의 — 재판정 없음");
            if let Some(window) = window {
                window.check_input(now)?;
            }
            Ok(())
        }
        WindowRequirement::Required => {
            let window = window.ok_or_else(|| session_denial(false))?;
            if window.input_validity_reason == Some(InputValidityReason::StopRestore)
                && (path != "/uapi/domestic-stock/v1/trading/order-cash" || tr != "TTTC0801U"
                    || body["ORD_DVSN"] != "22" || body["EXCG_ID_DVSN_CD"] != "KRX")
            {
                return Err(input_denial(false));
            }
            window.check(now)
        },
    }
}
pub(crate) fn record_undefined_window(
    path: &str,
    tr: &str,
    body: &Value,
    now: DateTime<Utc>,
    status: u16,
    response: Option<&crate::order_response::Decision>,
) -> Option<Value> {
    let WindowRequirement::Undefined(reason) = window_requirement(path, tr, body).ok()? else {
        return None;
    };
    let outcome = response.map(|d|d.outcome.as_str()).unwrap_or(crate::order_response::UNKNOWN);
    tracing::info!(
        path,
        tr,
        reason,
        http_status = status,
        broker_outcome = outcome,
        "세션 창 미정의 — 재판정 없음"
    );
    Some(
        json!({"classification":"undefined","reason":reason,"message":"세션 창 미정의 — 재판정 없음","response_utc":now.timestamp(),"broker_outcome":outcome}),
    )
}

pub(crate) fn check_window(
    now: DateTime<Utc>,
    operation: Operation,
    window: Option<ExecutionWindow>,
) -> Result<()> {
    if operation == Operation::Cancel {
        return Ok(());
    }
    window.ok_or_else(|| session_denial(false))?.check(now)
}
#[derive(Clone, Debug, Default)]
pub(crate) struct Policy {
    pub revision: String,
    pub supported: bool,
}
#[derive(Deserialize)]
#[serde(deny_unknown_fields)]
struct Document {
    version: u32,
    timezone: String,
    effective_start: String,
    start: String,
    end: String,
    operations: Vec<String>,
    venues: Vec<String>,
    supervised_max_seconds: u32,
    supervised_max_attempts: u32,
}
#[derive(Debug, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub(crate) struct Denial {
    pub code: String,
    pub message: String,
    pub policy_revision: String,
    pub sent: bool,
}
impl std::fmt::Display for Denial {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        write!(f, "{}: {}", self.code, self.message)
    }
}
impl std::error::Error for Denial {}
pub(crate) fn invalid() -> anyhow::Error {
    Denial {
        code: "n18_invalid_order_command".into(),
        message: "주문 시장·작업·최종 요청을 확인할 수 없어 전송하지 않았습니다".into(),
        policy_revision: policy().revision.clone(),
        sent: false,
    }
    .into()
}
impl Policy {
    pub fn parse(raw: &[u8]) -> Self {
        let mut p = Self {
            revision: hex::encode(Sha256::digest(raw)),
            supported: false,
        };
        let Ok(v) = strict_json(raw).and_then(|v| Ok(serde_json::from_value::<Document>(v)?))
        else {
            return p;
        };
        p.supported = v.version == 1
            && v.timezone == "Asia/Seoul"
            && v.effective_start == "2026-09-14"
            && v.start == "16:00:00"
            && v.end == "20:00:00"
            && v.operations == ["new", "increase", "revise", "protect", "reserve"]
            && v.venues == ["KRX", "NXT", "SOR"]
            && v.supervised_max_seconds == 60
            && v.supervised_max_attempts == 1;
        p
    }
    pub fn check(&self, _now: DateTime<Utc>, domestic: bool, operation: Operation) -> Result<()> {
        if !domestic || operation == Operation::Cancel {
            return Ok(());
        }
        if self.supported {
            return Ok(());
        }
        let code = "n18_policy_unavailable";
        Err(Denial {
            code: code.into(),
            message: "주문 차단 정책을 검증할 수 없어 국내 주문을 전송하지 않았습니다".into(),
            policy_revision: self.revision.clone(),
            sent: false,
        }
        .into())
    }
}
pub(crate) fn policy() -> &'static Policy {
    static POLICY: OnceLock<Policy> = OnceLock::new();
    POLICY.get_or_init(|| {
        if let Ok(path) = std::env::var("TEMPORARY_ORDER_POLICY_FILE") {
            return std::fs::read(path)
                .map(|v| Policy::parse(&v))
                .unwrap_or_default();
        }
        let path = PathBuf::from("/app/contracts/temporary-order-policy.json");
        if path.exists() {
            return std::fs::read(path)
                .map(|v| Policy::parse(&v))
                .unwrap_or_default();
        }
        let mut dir = std::env::current_dir().unwrap_or_default();
        for _ in 0..8 {
            let path = dir.join("contracts/temporary-order-policy.json");
            if path.exists() {
                return std::fs::read(path)
                    .map(|v| Policy::parse(&v))
                    .unwrap_or_default();
            };
            dir.pop();
        }
        Policy::default()
    })
}
pub(crate) fn readiness() -> Value {
    json!({"policy_revision":policy().revision,"supported":policy().supported})
}
pub(crate) fn check(operation: Operation) -> Result<()> {
    policy().check(Utc::now(), true, operation)
}
pub(crate) fn error_json(error: &anyhow::Error) -> Value {
    if let Some(d) = error.downcast_ref::<Denial>() {
        return json!({"status":"error","blocked":true,"code":d.code,"message":d.message,"policy_revision":d.policy_revision,"sent":false});
    }
    json!({"status":"error","code":"n18_invalid_order_command","message":"주문 요청을 확인할 수 없어 전송하지 않았습니다","sent":false})
}
pub(crate) fn cancel_operation(value: &str) -> Result<Operation> {
    match value {
        "01" => Ok(Operation::Revise),
        "02" => Ok(Operation::Cancel),
        _ => Err(invalid()),
    }
}
pub(crate) fn clean_path(path: &str) -> bool {
    path.starts_with('/')
        && !path.contains(['?', '#', '%', '\\'])
        && !path.contains("//")
        && !path.split('/').any(|p| p == "." || p == "..")
}
pub(crate) fn classify(path: &str, tr: &str, body: &Value) -> Result<(bool, Operation)> {
    if !clean_path(path)
        || !body.is_object()
        || body
            .as_object()
            .is_some_and(|fields| fields.values().any(|v| v.is_object() || v.is_array()))
    {
        return Err(invalid());
    };
    validate_keys(body)?;
    let prefix = "/uapi/domestic-stock/v1/trading/";
    if let Some(tail) = path.strip_prefix(prefix) {
        return Ok((
            true,
            match tail {
                "order-cash"
                    if ["TTTC0802U", "TTTC0801U", "TTTC0012U", "TTTC0011U"].contains(&tr) =>
                {
                    Operation::New
                }
                "order-credit" if ["TTTC0052U", "TTTC0051U"].contains(&tr) => Operation::New,
                "order-rvsecncl" if ["TTTC0013U", "TTTC0803U"].contains(&tr) => {
                    cancel_operation(body["RVSE_CNCL_DVSN_CD"].as_str().unwrap_or(""))?
                }
                "order-resv" if tr == "CTSC0008U" => Operation::Reserve,
                "order-resv-rvsecncl" if tr == "CTSC0009U" => Operation::Cancel,
                "order-resv-rvsecncl" if tr == "CTSC0013U" => Operation::Revise,
                _ => return Err(invalid()),
            },
        ));
    }
    // This is the existing registry/order_trid mapping, never a path-prefix pass.
    let allowed = match path {
        "/uapi/overseas-stock/v1/trading/order" => [
            "TTTT1002U",
            "TTTT1006U",
            "TTTS1002U",
            "TTTS1001U",
            "TTTS0202U",
            "TTTS1005U",
            "TTTS0305U",
            "TTTS0304U",
            "TTTS0308U",
            "TTTS0307U",
            "TTTS0311U",
            "TTTS0310U",
        ]
        .contains(&tr),
        "/uapi/overseas-stock/v1/trading/order-rvsecncl" => tr == "TTTT1004U",
        "/uapi/overseas-stock/v1/trading/daytime-order" => ["TTTS6036U", "TTTS6037U"].contains(&tr),
        "/uapi/overseas-stock/v1/trading/daytime-order-rvsecncl" => tr == "TTTS6038U",
        "/uapi/overseas-stock/v1/trading/order-resv" => {
            ["TTTT3014U", "TTTT3016U", "TTTS3013U"].contains(&tr)
        }
        "/uapi/overseas-stock/v1/trading/order-resv-ccnl" => tr == "TTTT3017U",
        "/uapi/domestic-futureoption/v1/trading/order" => ["TTTO1101U", "STTN1101U"].contains(&tr),
        "/uapi/domestic-futureoption/v1/trading/order-rvsecncl" => {
            ["TTTO1103U", "TTTN1103U"].contains(&tr)
        }
        "/uapi/overseas-futureoption/v1/trading/order" => tr == "OTFM3001U",
        "/uapi/overseas-futureoption/v1/trading/order-rvsecncl" => {
            ["OTFM3002U", "OTFM3003U"].contains(&tr)
        }
        "/uapi/domestic-bond/v1/trading/order-rvsecncl" => tr == "TTTC0953U",
        "/uapi/domestic-bond/v1/trading/buy" => tr == "TTTC0952U",
        "/uapi/domestic-bond/v1/trading/sell" => tr == "TTTC0958U",
        _ => false,
    };
    if !allowed {
        return Err(invalid());
    };
    let operation = match path {
        "/uapi/overseas-stock/v1/trading/order-rvsecncl"
        | "/uapi/overseas-stock/v1/trading/daytime-order-rvsecncl" => {
            cancel_operation(body["RVSE_CNCL_DVSN_CD"].as_str().unwrap_or(""))?
        }
        "/uapi/domestic-futureoption/v1/trading/order-rvsecncl"
        | "/uapi/domestic-bond/v1/trading/order-rvsecncl" => {
            match body["RVSE_CNCL_DVSN_CD"].as_str() {
                Some("02") => Operation::Cancel,
                Some("01") => Operation::Revise,
                _ => Operation::New,
            }
        }
        "/uapi/overseas-stock/v1/trading/order-resv-ccnl" => Operation::Cancel,
        "/uapi/overseas-futureoption/v1/trading/order-rvsecncl" if tr == "OTFM3003U" => {
            if body["FM_MKPR_CVSN_YN"] == "N" {
                Operation::Cancel
            } else {
                Operation::New
            }
        }
        _ => Operation::New,
    };
    Ok((false, operation))
}
fn validate_keys(v: &Value) -> Result<()> {
    match v {
        Value::Object(m) => {
            let mut seen = HashSet::new();
            for (k, v) in m {
                if !k.is_ascii() || !seen.insert(k.to_lowercase()) {
                    return Err(invalid());
                };
                validate_keys(v)?
            }
        }
        Value::Array(a) => {
            for v in a {
                validate_keys(v)?
            }
        }
        _ => {}
    };
    Ok(())
}

// Deserialize before constructing Value, preserving duplicate-key evidence.
struct StrictValue<const ALLOW_CASE: bool>(Value);
impl<'de, const ALLOW_CASE: bool> Deserialize<'de> for StrictValue<ALLOW_CASE> {
    fn deserialize<D: serde::Deserializer<'de>>(
        deserializer: D,
    ) -> std::result::Result<Self, D::Error> {
        struct Visitor<const ALLOW_CASE: bool>;
        impl<'de, const ALLOW_CASE: bool> serde::de::Visitor<'de> for Visitor<ALLOW_CASE> {
            type Value = StrictValue<ALLOW_CASE>;
            fn expecting(&self, f: &mut std::fmt::Formatter) -> std::fmt::Result {
                f.write_str("unambiguous JSON")
            }
            fn visit_map<M: serde::de::MapAccess<'de>>(
                self,
                mut map: M,
            ) -> std::result::Result<Self::Value, M::Error> {
                let mut out = serde_json::Map::new();
                let mut keys = HashSet::new();
                while let Some((k, v)) = map.next_entry::<String, StrictValue<ALLOW_CASE>>()? {
                    if !k.is_ascii() || !keys.insert(if ALLOW_CASE { k.clone() } else { k.to_lowercase() }) {
                        return Err(serde::de::Error::custom("duplicate or aliased key"));
                    };
                    out.insert(k, v.0);
                }
                Ok(StrictValue(Value::Object(out)))
            }
            fn visit_seq<S: serde::de::SeqAccess<'de>>(
                self,
                mut seq: S,
            ) -> std::result::Result<Self::Value, S::Error> {
                let mut out = vec![];
                while let Some(v) = seq.next_element::<StrictValue<ALLOW_CASE>>()? {
                    out.push(v.0)
                }
                Ok(StrictValue(Value::Array(out)))
            }
            fn visit_bool<E: serde::de::Error>(
                self,
                v: bool,
            ) -> std::result::Result<Self::Value, E> {
                Ok(StrictValue(v.into()))
            }
            fn visit_i64<E: serde::de::Error>(self, v: i64) -> std::result::Result<Self::Value, E> {
                Ok(StrictValue(v.into()))
            }
            fn visit_u64<E: serde::de::Error>(self, v: u64) -> std::result::Result<Self::Value, E> {
                Ok(StrictValue(v.into()))
            }
            fn visit_f64<E: serde::de::Error>(self, v: f64) -> std::result::Result<Self::Value, E> {
                Ok(StrictValue(v.into()))
            }
            fn visit_str<E: serde::de::Error>(
                self,
                v: &str,
            ) -> std::result::Result<Self::Value, E> {
                Ok(StrictValue(v.into()))
            }
            fn visit_none<E: serde::de::Error>(self) -> std::result::Result<Self::Value, E> {
                Ok(StrictValue(Value::Null))
            }
            fn visit_unit<E: serde::de::Error>(self) -> std::result::Result<Self::Value, E> {
                Ok(StrictValue(Value::Null))
            }
        }
        deserializer.deserialize_any(Visitor::<ALLOW_CASE>)
    }
}
pub(crate) fn strict_json(raw: &[u8]) -> Result<Value> {
    if raw.len() > 65536 {
        bail!("n18 request limit")
    };
    Ok(serde_json::from_slice::<StrictValue<false>>(raw)?.0)
}

// Exact duplicate keys remain invalid. The response adapter permits only its
// documented identifier spellings to coexist; requests keep strict_json above.
pub(crate) fn strict_response_json(raw: &[u8]) -> Result<Value> {
    anyhow::ensure!(raw.len() <= 8 << 20, "n18 response limit");
    Ok(serde_json::from_slice::<StrictValue<true>>(raw)?.0)
}

// The response timestamp never changes whether the broker accepted the order.
pub(crate) fn record_response(
    window: Option<ExecutionWindow>,
    now: DateTime<Utc>,
    status: u16,
    response: Option<&crate::order_response::Decision>,
) -> Option<Value> {
    let window = window?;
    let outcome = response.map(|d|d.outcome.as_str()).unwrap_or(crate::order_response::UNKNOWN);
    let after = window.end_utc > 0 && now.timestamp() >= window.end_utc;
    let after_input = window
        .input_valid_until_utc
        .is_some_and(|end| now.timestamp() >= end);
    if after || after_input {
        tracing::warn!(
            window_end_utc = window.end_utc,
            response_utc = now.timestamp(),
            http_status = status,
            broker_outcome = outcome,
            "order response after session end"
        );
    }
    Some(
        json!({"window_end_utc":window.end_utc,"response_utc":now.timestamp(),"after_session_end":after,"input_valid_until_utc":window.input_valid_until_utc,"after_input_expiry":after_input,"broker_outcome":outcome}),
    )
}
