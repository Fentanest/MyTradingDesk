//! Operator consent shared by direct KIS writes and watch-bot execution.
use serde_json::{json, Value};
pub(crate) const MESSAGE: &str =
    "실전 주문이 꺼져 있습니다. 설정에서 실전 주문을 켠 뒤 다시 시도해 주세요.";
pub(crate) const CODE: &str = "live_orders_disabled";
fn enabled_value(value: &str) -> bool {
    value.trim().eq_ignore_ascii_case("true")
}
pub(crate) fn enabled() -> bool {
    enabled_value(&std::env::var("WTS_LIVE_ORDERS_ENABLED").unwrap_or_default())
}
pub(crate) fn require() -> Result<(), String> {
    if enabled() {
        Ok(())
    } else {
        Err(MESSAGE.into())
    }
}
pub(crate) fn require_workspace(kind: &str) -> Result<(), String> {
    if super::watch_bot::normalize_workspace_kind(kind) == "dry-run" {
        Ok(())
    } else {
        require()
    }
}
pub(crate) fn error_json() -> Value {
    json!({"status":"error", "sent":false, "code":CODE, "reason_code":CODE, "message":MESSAGE})
}
#[cfg(test)]
mod tests {
    use super::*;
    #[test]
    fn explicit_consent_only() {
        for value in ["", "false", "1", "yes", "invalid"] {
            assert!(!enabled_value(value));
        }
        assert!(enabled_value("true"));
        assert!(enabled_value(" TRUE "));
    }
    #[test]
    fn simulation_remains_available() {
        assert!(require_workspace("dry-run").is_ok());
    }
}

#[cfg(test)]
mod endpoint_tests {
    use super::*;
    use axum::{
        extract::{Path, State},
        Json,
    };
    use std::sync::Arc;
    #[tokio::test]
    async fn disabled_endpoints_stop_before_credentials_or_workspace() {
        let _fixture_guard = crate::history_cache::lock_owner_tests();
        assert!(
            !enabled(),
            "run disabled endpoint test with WTS_LIVE_ORDERS_ENABLED=false"
        );
        let test_temp = crate::test_temp::TestTempDir::new("wts-live-lock");
        let root = test_temp.path().to_path_buf();
        let state = Arc::new(crate::series_fetch::tests::n7f_test_state(
            &root,
            "http://127.0.0.1:1",
        ));
        let req = serde_json::from_value(
            json!({"stock_code":"005930", "action":"BUY", "price":1, "quantity":1, "mode":"prod"}),
        )
        .unwrap();
        assert_eq!(
            crate::order_api::order_execute(State(state.clone()), Json(req))
                .await
                .0["code"],
            CODE
        );
        let raw = axum::body::Bytes::from_static(b"{}");
        let supervised = crate::n18_supervised::submit(Default::default(), raw.clone()).await;
        assert_eq!(supervised.status(), axum::http::StatusCode::FORBIDDEN);
        let body = axum::body::to_bytes(supervised.into_body(), 4096)
            .await
            .unwrap();
        let body: Value = serde_json::from_slice(&body).unwrap();
        assert_eq!(body["code"], CODE);
        assert_eq!(body["sent"], false);
        assert_eq!(body["message"], MESSAGE);
        assert_eq!(
            crate::order_api::order_cancel(State(state.clone()), Default::default(), raw.clone())
                .await
                .0["code"],
            CODE
        );
        assert_eq!(
            crate::order_api::order_proxy(State(state.clone()), raw)
                .await
                .0["code"],
            CODE
        );
        let req = serde_json::from_value(json!({"workspace_kind":"live-order", "execution_provider":"kis", "live_confirmed":true})).unwrap();
        assert_eq!(
            crate::watch_bot_api::auto_trading_start_job(
                State(state),
                Path("missing".into()),
                Json(req)
            )
            .await
            .0["code"],
            CODE
        );
    }
}
