//! Track 12 HTTP non-2xx envelope boundary.
//!
//! Successful and in-band domain payloads are never rewritten. LS-origin 502
//! bodies under `/api/ls/*` remain byte-identical broker-delivery evidence;
//! exempting the whole LS route family was rejected because local 400/422/503
//! failures still belong to this service's transport contract.

use axum::{
    body::{to_bytes, Body},
    extract::Request,
    http::{header, StatusCode},
    middleware::Next,
    response::Response,
};
use serde_json::{json, Value};

fn error_code(status: StatusCode) -> &'static str {
    match status.as_u16() {
        400 => "invalid_request",
        401 => "unauthorized",
        403 => "forbidden",
        404 => "not_found",
        405 => "method_not_allowed",
        409 => "conflict",
        422 => "validation_error",
        429 => "rate_limited",
        500 => "internal_error",
        502 => "upstream_error",
        503 => "service_unavailable",
        504 => "upstream_timeout",
        _ => "http_error",
    }
}

fn message_from_details(details: &Value, status: StatusCode) -> String {
    if let Some(message) = details
        .as_str()
        .map(str::trim)
        .filter(|value| !value.is_empty())
    {
        return screen_message(status, message);
    }
    if let Some(payload) = details.as_object() {
        for key in ["message", "detail", "error"] {
            if let Some(message) = payload
                .get(key)
                .and_then(Value::as_str)
                .map(str::trim)
                .filter(|value| !value.is_empty())
            {
                return screen_message(status, message);
            }
        }
    }
    screen_message(status, "")
}

// Keep transport details and machine codes intact; only the human message changes.
fn screen_message(status: StatusCode, message: &str) -> String {
    if message.chars().any(|ch| ('가'..='힣').contains(&ch)) {
        return message.to_string();
    }
    match status.as_u16() {
        400 | 422 => "조회 조건이나 입력 내용을 확인해 주세요.",
        401 => "인증이 필요합니다. 로그인과 계좌 연결 상태를 확인해 주세요.",
        403 => "이 요청을 실행할 권한이 없습니다. 계정 설정을 확인해 주세요.",
        404 => "요청한 자료를 찾을 수 없습니다. 요청 내용을 확인해 주세요.",
        405 => "지원하지 않는 요청입니다. 화면을 새로고침해 주세요.",
        409 => "현재 상태에서는 처리할 수 없습니다. 최신 상태를 확인해 주세요.",
        429 => "요청이 많습니다. 잠시 후 다시 시도해 주세요.",
        _ => "자료를 불러오지 못했습니다. 잠시 후 다시 시도해 주세요.",
    }.to_string()
}

fn normalize_error_payload(status: StatusCode, body: &[u8]) -> Vec<u8> {
    let details = if body.is_empty() {
        Value::Null
    } else {
        serde_json::from_slice(body)
            .unwrap_or_else(|_| Value::String(String::from_utf8_lossy(body).trim().to_string()))
    };
    if details.as_object().is_some_and(|payload| {
        payload.get("code").and_then(Value::as_str).is_some()
            && payload.get("message").and_then(Value::as_str).is_some()
            && payload.contains_key("details")
    }) {
        let mut payload = details.clone();
        payload["message"] = json!(screen_message(status, details["message"].as_str().unwrap()));
        return serde_json::to_vec(&payload).expect("HTTP error envelope is serializable");
    }
    serde_json::to_vec(&json!({
        "code": error_code(status),
        "message": message_from_details(&details, status),
        "details": details,
    }))
    .expect("HTTP error envelope is serializable")
}

pub(crate) async fn normalize_http_errors(request: Request, next: Next) -> Response {
    let path = request.uri().path().to_string();
    let response = next.run(request).await;
    let status = response.status();
    if !status.is_client_error() && !status.is_server_error() {
        return response;
    }
    if status == StatusCode::BAD_GATEWAY && path.starts_with("/api/ls/") {
        return response;
    }

    let (mut parts, body) = response.into_parts();
    let raw = to_bytes(body, 1024 * 1024).await.unwrap_or_default();
    let normalized = normalize_error_payload(status, &raw);
    parts.headers.remove(header::CONTENT_LENGTH);
    parts.headers.insert(
        header::CONTENT_TYPE,
        header::HeaderValue::from_static("application/json; charset=utf-8"),
    );
    Response::from_parts(parts, Body::from(normalized))
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn representative_error_fixtures_use_stable_codes_and_messages() {
        for (status, code, message) in [
            (StatusCode::BAD_REQUEST, "invalid_request", "조회 조건이나 입력 내용을 확인해 주세요."),
            (StatusCode::NOT_FOUND, "not_found", "요청한 자료를 찾을 수 없습니다. 요청 내용을 확인해 주세요."),
            (StatusCode::CONFLICT, "conflict", "현재 상태에서는 처리할 수 없습니다. 최신 상태를 확인해 주세요."),
            (StatusCode::UNPROCESSABLE_ENTITY, "validation_error", "조회 조건이나 입력 내용을 확인해 주세요."),
            (StatusCode::INTERNAL_SERVER_ERROR, "internal_error", "자료를 불러오지 못했습니다. 잠시 후 다시 시도해 주세요."),
        ] {
            let raw = br#"{"detail":"fixture message"}"#;
            let payload: Value =
                serde_json::from_slice(&normalize_error_payload(status, raw)).unwrap();
            assert_eq!(payload["code"], code);
            assert_eq!(payload["message"], message);
            assert_eq!(payload["details"]["detail"], "fixture message");
        }
    }

    #[test]
    fn human_message_keeps_original_machine_error() {
        let original = json!({"error":"range_not_supported","message":"전체 세션 차트는 분봉에서만 조회할 수 있습니다."});
        let body = normalize_error_payload(StatusCode::BAD_REQUEST, &serde_json::to_vec(&original).unwrap());
        let payload: Value = serde_json::from_slice(&body).unwrap();
        assert_eq!(payload["code"], "invalid_request");
        assert_eq!(payload["message"], "전체 세션 차트는 분봉에서만 조회할 수 있습니다.");
        assert_eq!(payload["details"], original);
        let legacy = json!({"code":"history_cache_unavailable","message":"read_failed","details":{"reason":"read_failed"}});
        let body = normalize_error_payload(StatusCode::SERVICE_UNAVAILABLE, &serde_json::to_vec(&legacy).unwrap());
        let payload: Value = serde_json::from_slice(&body).unwrap();
        assert_eq!(payload["message"], "자료를 불러오지 못했습니다. 잠시 후 다시 시도해 주세요.");
        assert_eq!(payload["code"], legacy["code"]);
        assert_eq!(payload["details"], legacy["details"]);
    }

}
