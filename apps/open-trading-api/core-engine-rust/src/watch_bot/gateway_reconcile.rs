//! Shared gateway order reconciliation (WTS #16): the core pulls the gateway's
//! pending decisions, re-decides each with the Rust single decision function,
//! applies the contract's ledger effect to the job-owned ledger exactly once and
//! ACKs. A Go/Rust disagreement is rejected and the operation stays unresolved.

use core_engine_rust::order_reconcile::{decide, Contract, Decision, Input};
use serde::Deserialize;
use serde_json::{json, Value};

use super::model::WatchBotApprovalCandidate;
use super::{WatchBotFill, WatchBotMoney};

/// One pending operation as the gateway reports it
/// (`GET /internal/watch-bot/order-reconcile/pending`).
#[derive(Debug, Deserialize)]
pub(super) struct PendingOperation {
    pub operation_id: String,
    #[serde(default)]
    pub symbol: String,
    #[serde(default)]
    pub market: String,
    #[serde(default)]
    pub trading_date: String,
    #[serde(default)]
    pub decision_revision: u64,
    #[serde(default)]
    pub owner_accounting_revision: u64,
    #[serde(default)]
    pub order_no: String,
    pub input: Input,
    pub decision: Decision,
    /// Confirmed cumulative filled quantity / amount from the broker evidence.
    #[serde(default)]
    pub filled_qty: Option<u64>,
    #[serde(default)]
    pub cumulative_amount: Option<u64>,
}

#[derive(Debug, PartialEq, Eq)]
pub(super) enum Applied {
    /// Nothing is applied; the operation stays unresolved / reservation kept.
    Kept,
    /// Applied (or already applied: `changed == false`); ACK this state.
    Acked {
        changed: bool,
        order_no: String,
        cursor: u64,
        amount: u64,
    },
}

fn whole(value: &str) -> Option<u64> {
    value.trim().parse::<u64>().ok()
}

/// Verify the gateway decision with `decide` and apply its ledger effect.
/// Never resends, never releases a reservation, never adds a fill twice.
pub(super) fn apply_gateway_reconcile_decision(
    fills: &mut [WatchBotFill],
    approvals: &mut [WatchBotApprovalCandidate],
    contract: &Contract,
    op: &PendingOperation,
    costs: &super::cost_schedule::JobCostPolicy,
    money: WatchBotMoney,
) -> Result<Applied, String> {
    if op.input.operation_id != op.operation_id || decide(contract, &op.input) != op.decision {
        return Err("대사 판정 불일치 · 적용 거부".into());
    }
    if !matches!(op.decision.status.as_str(), "confirmed" | "operator_closed") {
        return Ok(Applied::Kept);
    }
    let effect = op.decision.ledger_effect.as_str();
    if matches!(effect, "none" | "reopen" | "close_keep_reservation") {
        // no_such_order_confirmed: closed but the reservation is kept and
        // nothing is resent.
        return Ok(Applied::Kept);
    }
    let resolution = op.input.resolution.as_ref();
    let order_no = resolution
        .map(|r| r.order_no.trim())
        .filter(|no| !no.is_empty())
        .unwrap_or_else(|| op.order_no.trim())
        .to_string();
    let index = fills
        .iter()
        .position(|fill| {
            !fill.dry_run
                && fill.stock_code.eq_ignore_ascii_case(&op.symbol)
                && (fill.client_intent_id.as_deref() == Some(op.operation_id.as_str())
                    || (!order_no.is_empty() && fill.order_id.as_deref() == Some(order_no.as_str())))
        })
        .ok_or_else(|| "대사 대상 주문이 소유 장부에 없습니다".to_string())?;
    let mut changed = false;
    if fills[index].order_id.is_none() {
        if order_no.is_empty() {
            return Err("대사 주문번호 없음".into());
        }
        let intent = fills[index].client_intent_id.clone().unwrap_or_default();
        super::reconcile::bind_reconciled_live_order_intent(fills, approvals, &intent, &order_no)?;
        changed = true;
    } else if !order_no.is_empty() && fills[index].order_id.as_deref() != Some(order_no.as_str()) {
        return Err("대사 주문번호가 장부와 다릅니다".into());
    }
    let wants_fill = matches!(
        effect,
        "apply_cumulative_fill"
            | "apply_cumulative_fill_keep_remainder"
            | "bind_and_apply_cumulative_fill"
            | "bind_replacement_and_apply_cumulative_fill"
            | "apply_cancel_with_fills"
    );
    if !wants_fill && !matches!(effect, "bind_only_keep_reservation") {
        return Err(format!("알 수 없는 대사 효과 · {effect}"));
    }
    // Contract: filled_qty_confirmed carries the cumulative filled quantity in
    // `quantity` (`filled` stays empty); cancel_confirmed carries it in `filled`
    // (zero explicit). Other operator assertions apply no fill.
    let filled = match resolution {
        Some(r) if r.assertion == "filled_qty_confirmed" => {
            if !r.filled.is_empty() {
                return Err("관리자 체결 수량 필드 불일치".into());
            }
            whole(&r.quantity).filter(|quantity| *quantity > 0).ok_or("관리자 체결 수량 형식 오류")?
        }
        Some(r) if r.assertion == "cancel_confirmed" => whole(&r.filled).ok_or("관리자 체결 수량 형식 오류")?,
        Some(_) => 0,
        None => op.filled_qty.unwrap_or(0),
    };
    if wants_fill && filled > 0 {
        let amount = op
            .cumulative_amount
            .filter(|amount| *amount > 0)
            .ok_or_else(|| format!("대사 실제 체결 금액 미확인 · 주문번호 {order_no}"))?;
        let fill = &fills[index];
        let mut event = super::WatchBotRuntimeEventEnvelope {
            kind: "order_fill".into(),
            provider: fill.provider.clone(),
            profile: fill.profile.clone(),
            account: fill.account.clone(),
            market: op.market.clone(),
            symbol: fill.stock_code.clone(),
            order_id: Some(order_no.clone()),
            fill_id: Some(format!("reconcile:{order_no}:{filled}")),
            side: Some(fill.side.clone()),
            fill_qty: Some(filled),
            fill_price: Some(money.to_display(amount / filled)),
            event_at: super::lifecycle::now_rfc3339(),
            received_at: super::lifecycle::now_rfc3339(),
            source: "order-reconcile".into(),
            ..super::WatchBotRuntimeEventEnvelope::default()
        };
        event.data.insert("order_date".into(), Value::from(op.trading_date.clone()));
        event.data.insert("cumulative_filled_qty".into(), Value::from(filled));
        event.data.insert("cumulative_filled_amount".into(), Value::from(amount));
        // Cumulative dedupe: a redelivery or a smaller cursor is a no-op.
        changed |= super::reconcile::apply_runtime_fill_event(fills, &event, costs, money)?;
    }
    let fill = &fills[index];
    Ok(Applied::Acked {
        changed,
        order_no,
        cursor: fill.quantity,
        amount: fill.gross_amount.unwrap_or_default(),
    })
}

/// Internal shared-reconcile endpoints, signed like the stop endpoints.
pub(super) struct ReconcileClient<'a> {
    pub http: &'a reqwest::Client,
    pub base: &'a str,
    pub user_id: &'a str,
    pub mode: &'a str,
    pub provider: &'a str,
    pub profile: &'a str,
}

impl ReconcileClient<'_> {
    fn url(&self, action: &str) -> String {
        format!("{}/internal/watch-bot/order-reconcile/{action}", self.base.trim_end_matches('/'))
    }

    fn headers(&self, request: reqwest::RequestBuilder, raw: &[u8]) -> Result<reqwest::RequestBuilder, String> {
        let signature = crate::order_execution_window::sign_gateway_order_input(raw)
            .map_err(|_| "대사 내부 인증을 사용할 수 없습니다".to_string())?;
        Ok(request
            .header("X-User-Id", super::sanitize_user_id(self.user_id))
            .header("X-Trade-Mode", self.mode)
            .header("X-Execution-Broker", self.provider)
            .header("X-Execution-Profile", self.profile)
            .header("X-Order-Input-Signature", signature))
    }

    async fn post(&self, action: &str, payload: &Value) -> Result<Value, String> {
        let raw = serde_json::to_vec(payload).map_err(|error| error.to_string())?;
        let response = self
            .headers(self.http.post(self.url(action)).header("Content-Type", "application/json"), &raw)?
            .body(raw)
            .send()
            .await
            .map_err(|error| error.to_string())?;
        let status = response.status();
        let body: Value = response.json().await.map_err(|error| error.to_string())?;
        if status.is_success() || status == reqwest::StatusCode::CONFLICT {
            return Ok(body);
        }
        Err(format!("대사 {action} 거절 · HTTP {}", status.as_u16()))
    }

    /// Pre-registration. `Ok(())` only on an explicit `registered:true`.
    /// A block/failure means no physical send for new/replace/stop.
    pub(super) async fn register(&self, payload: &Value) -> Result<(), String> {
        let body = self.post("register", payload).await?;
        if body["registered"] == true && body["operation_id"] == payload["operation_id"] {
            Ok(())
        } else {
            Err(body["code"].as_str().unwrap_or("order_reconcile_register_denied").to_string())
        }
    }

    pub(super) async fn result(&self, payload: &Value) -> Result<(), String> {
        self.post("result", payload).await.map(|_| ())
    }

    /// Post-send egress evidence of an independent cancel that could not be
    /// pre-registered; the reconciler later recovers it by the original number.
    pub(super) async fn unregistered_cancel(&self, payload: &Value) -> Result<(), String> {
        self.post("unregistered-cancel", payload).await.map(|_| ())
    }

    pub(super) async fn pending(&self, job_id: &str, market: &str) -> Result<Vec<PendingOperation>, String> {
        let query = format!(
            "user_id={}&job_id={job_id}&provider={}&profile={}&market={market}",
            super::sanitize_user_id(self.user_id), self.provider, self.profile
        );
        let response = self
            .headers(self.http.get(format!("{}?{query}", self.url("pending"))), query.as_bytes())?
            .send()
            .await
            .map_err(|error| error.to_string())?
            .error_for_status()
            .map_err(|error| error.to_string())?;
        #[derive(Deserialize)]
        struct Body {
            operations: Vec<PendingOperation>,
        }
        Ok(response.json::<Body>().await.map_err(|error| error.to_string())?.operations)
    }

    pub(super) async fn ack(&self, op: &PendingOperation, applied: &Applied, owner_revision: u64) -> Result<(), String> {
        let Applied::Acked { order_no, cursor, amount, .. } = applied else {
            return Ok(());
        };
        let body = self
            .post(
                "ack",
                &json!({
                    "operation_id": op.operation_id,
                    "decision_revision": op.decision_revision,
                    "owner_accounting_revision": owner_revision,
                    "order_no": order_no,
                    "cumulative_cursor": cursor.to_string(),
                    "cumulative_amount": amount.to_string(),
                    "applied_at": super::lifecycle::now_rfc3339(),
                }),
            )
            .await?;
        if body.get("error").is_some() {
            return Err("대사 ACK 거절".into());
        }
        Ok(())
    }

    /// Pull → verify (Rust `decide`) → apply → **durable save** → ACK.
    /// `persist` writes the job atomically and returns the new revision; no ACK
    /// is sent unless it succeeded. A rejected operation stays unresolved and
    /// is reported; the others continue.
    pub(super) async fn pull_persist_ack<F, Fut>(
        &self,
        market: &str,
        job: &mut super::WatchBotPersistedJob,
        contract: &Contract,
        costs: &super::cost_schedule::JobCostPolicy,
        money: WatchBotMoney,
        persist: F,
    ) -> Result<(Vec<String>, Option<u64>), String>
    where
        F: FnOnce(super::WatchBotPersistedJob) -> Fut,
        Fut: std::future::Future<Output = Result<u64, String>>,
    {
        let job_id = job.config.id.clone();
        let mut errors = Vec::new();
        let mut applied_ops = Vec::new();
        for op in self.pending(&job_id, market).await? {
            match apply_gateway_reconcile_decision(
                &mut job.fills, &mut job.approval_candidates, contract, &op, costs, money,
            ) {
                Ok(applied) => applied_ops.push((op, applied)),
                Err(error) => errors.push(format!("{}: {error}", op.operation_id)),
            }
        }
        let changed = applied_ops.iter().any(|(_, applied)| matches!(applied, Applied::Acked { changed: true, .. }));
        let revision = if changed { Some(persist(job.clone()).await?) } else { None };
        for (op, applied) in &applied_ops {
            if let Err(error) = self.ack(op, applied, revision.unwrap_or(op.owner_accounting_revision)).await {
                errors.push(format!("{}: {error}", op.operation_id));
            }
        }
        Ok((errors, revision))
    }
}

/// `sha256(provider \0 profile \0 raw_account)[:16]` — the wire account scope
/// key; the raw account number never leaves the core.
pub(super) fn account_ref(provider: &str, profile: &str, account: &str) -> String {
    use sha2::Digest;
    let digest = sha2::Sha256::digest(format!("{provider}\0{profile}\0{account}").as_bytes());
    hex::encode(digest)[..16].to_string()
}

#[cfg(test)]
mod tests {
    use super::*;
    use core_engine_rust::order_reconcile::Resolution;
    use std::sync::{atomic::{AtomicUsize, Ordering}, Arc};

    fn contract() -> Contract {
        serde_json::from_str(include_str!("../../../contracts/order-reconcile-v1.json")).unwrap()
    }

    fn costs() -> super::super::cost_schedule::JobCostPolicy {
        super::super::cost_schedule::JobCostPolicy::explicit(0.0, 0.0, 0.0)
    }

    fn owned_fill() -> WatchBotFill {
        WatchBotFill {
            id: "intent-1".into(),
            timestamp: "2026-08-25T09:00:00+09:00".into(),
            stock_code: "005930".into(),
            side: "BUY".into(),
            provider: "kiwoom".into(),
            profile: "prod".into(),
            client_intent_id: Some("intent-1".into()),
            submitted_quantity: Some(10),
            remaining_quantity: Some(10),
            reconciliation_status: Some("submission_unknown".into()),
            ..WatchBotFill::default()
        }
    }

    fn live_input() -> Input {
        Input {
            operation_id: "intent-1".into(), version: 1, operation: "new".into(),
            expected_scope: "scope".into(), observed_scope: "scope".into(),
            expected_order_no: "9001".into(), order_no: "9001".into(), original_order_no: "9001".into(),
            read_ok: true, complete: true, candidates: 1, identity: "order_number".into(),
            state: "live".into(), ordered: "10".into(), filled: "5".into(), remaining: "5".into(),
            ..Input::default()
        }
    }

    fn operation(input: Input, amount: Option<u64>) -> PendingOperation {
        let decision = decide(&contract(), &input);
        PendingOperation {
            operation_id: "intent-1".into(), symbol: "005930".into(), market: "kr".into(),
            trading_date: "20260825".into(), decision_revision: 2, owner_accounting_revision: 0,
            order_no: "9001".into(), input, decision, filled_qty: Some(5), cumulative_amount: amount,
        }
    }

    fn closed(assertion: &str, order_no: &str, quantity: &str, filled: &str) -> Input {
        let mut input = Input {
            operation_id: "intent-1".into(), version: 1, operation: "new".into(),
            expected_scope: "scope".into(), ..Input::default()
        };
        input.resolution = Some(Resolution {
            operation_id: "intent-1".into(), scope: "scope".into(), actor: "admin_session".into(),
            explicit: true, verified: true, evidence_ref: "gateway:fixture".into(),
            evidence_sha256: "a".repeat(64), reason: "관리자 확인".into(),
            at: "2026-08-25T09:30:00Z".into(), assertion: assertion.into(),
            order_no: order_no.into(), quantity: quantity.into(), filled: filled.into(),
        });
        input
    }

    #[test]
    fn go_rust_disagreement_is_rejected_and_redelivery_is_idempotent() {
        let mut fills = vec![owned_fill()];
        let mut approvals = vec![];
        let mut tampered = operation(live_input(), Some(350_000));
        tampered.decision.reason = "broker_terminal".into();
        assert!(apply_gateway_reconcile_decision(&mut fills, &mut approvals, &contract(), &tampered, &costs(), WatchBotMoney::KRW).is_err());
        assert!(fills[0].order_id.is_none() && fills[0].quantity == 0);

        let op = operation(live_input(), Some(350_000));
        let first = apply_gateway_reconcile_decision(&mut fills, &mut approvals, &contract(), &op, &costs(), WatchBotMoney::KRW).unwrap();
        assert_eq!(first, Applied::Acked { changed: true, order_no: "9001".into(), cursor: 5, amount: 350_000 });
        assert_eq!(fills[0].order_id.as_deref(), Some("9001"));
        let again = apply_gateway_reconcile_decision(&mut fills, &mut approvals, &contract(), &op, &costs(), WatchBotMoney::KRW).unwrap();
        assert_eq!(again, Applied::Acked { changed: false, order_no: "9001".into(), cursor: 5, amount: 350_000 });
        assert_eq!(fills[0].quantity, 5);
        // A missing actual amount is never invented.
        let mut fresh = vec![owned_fill()];
        assert!(apply_gateway_reconcile_decision(&mut fresh, &mut approvals, &contract(), &operation(live_input(), None), &costs(), WatchBotMoney::KRW).is_err());
    }

    #[test]
    fn operator_closed_assertions_follow_the_decided_effect_only() {
        let mut approvals = vec![];
        // no_such_order_confirmed: closed, reservation kept, nothing applied.
        let mut fills = vec![owned_fill()];
        let op = operation(closed("no_such_order_confirmed", "", "", ""), None);
        assert_eq!(op.decision.status, "operator_closed");
        assert_eq!(op.decision.ledger_effect, "close_keep_reservation");
        assert_eq!(apply_gateway_reconcile_decision(&mut fills, &mut approvals, &contract(), &op, &costs(), WatchBotMoney::KRW).unwrap(), Applied::Kept);
        assert!(fills[0].order_id.is_none());
        assert_eq!(fills[0].remaining_quantity, Some(10));

        // order_found_with_number: bind only, no fill.
        let mut fills = vec![owned_fill()];
        let op = operation(closed("order_found_with_number", "9001", "10", ""), None);
        let applied = apply_gateway_reconcile_decision(&mut fills, &mut approvals, &contract(), &op, &costs(), WatchBotMoney::KRW).unwrap();
        assert!(matches!(applied, Applied::Acked { changed: true, cursor: 0, .. }));
        assert_eq!(fills[0].order_id.as_deref(), Some("9001"));
        assert_eq!(fills[0].quantity, 0);

        // filled_qty_confirmed: cumulative N applied once, never added twice.
        let mut fills = vec![owned_fill()];
        let mut op = operation(closed("filled_qty_confirmed", "9001", "5", ""), Some(350_000));
        op.filled_qty = None;
        let first = apply_gateway_reconcile_decision(&mut fills, &mut approvals, &contract(), &op, &costs(), WatchBotMoney::KRW).unwrap();
        assert!(matches!(first, Applied::Acked { changed: true, cursor: 5, .. }));
        let second = apply_gateway_reconcile_decision(&mut fills, &mut approvals, &contract(), &op, &costs(), WatchBotMoney::KRW).unwrap();
        assert!(matches!(second, Applied::Acked { changed: false, cursor: 5, .. }));
        assert_eq!(fills[0].quantity, 5);

        // cancel_confirmed with explicit zero fills binds without a fill.
        let mut fills = vec![owned_fill()];
        let op = operation(closed("cancel_confirmed", "9001", "10", "0"), None);
        let applied = apply_gateway_reconcile_decision(&mut fills, &mut approvals, &contract(), &op, &costs(), WatchBotMoney::KRW).unwrap();
        assert!(matches!(applied, Applied::Acked { cursor: 0, .. }));
        assert_eq!(fills[0].quantity, 0);
    }

    #[tokio::test]
    async fn registration_denial_and_unregistered_cancel_and_pull_ack() {
        use axum::{extract::State, http::StatusCode, routing::{get, post}, Json, Router};
        let _consent = super::super::tests::MockLiveConsent::enable();
        let root = std::env::temp_dir().join(format!("s2-reconcile-{}-{}", std::process::id(), chrono::Utc::now().timestamp_nanos_opt().unwrap()));
        let _key = super::super::gateway::GatewayInputFixture::for_root(&root);
        let acks = Arc::new(AtomicUsize::new(0));
        let cancels = Arc::new(AtomicUsize::new(0));
        let op = operation(live_input(), Some(350_000));
        let pending = json!({"operations":[{
            "operation_id": op.operation_id, "symbol": op.symbol, "market": op.market,
            "trading_date": op.trading_date, "decision_revision": 2, "order_no": "9001",
            "input": {"operation_id":"intent-1","version":1,"operation":"new","expected_scope":"scope",
                "observed_scope":"scope","expected_order_no":"9001","order_no":"9001","original_order_no":"9001",
                "read_ok":true,"complete":true,"candidates":1,"identity":"order_number","state":"live",
                "ordered":"10","filled":"5","remaining":"5"},
            "decision": serde_json::to_value(&op.decision).unwrap(),
            "filled_qty": 5, "cumulative_amount": 350000}]});
        let app = Router::new()
            .route("/internal/watch-bot/order-reconcile/register", post(|| async {
                (StatusCode::CONFLICT, Json(json!({"registered": false, "blocked": true, "code": "symbol_reconcile_locked"})))
            }))
            .route("/internal/watch-bot/order-reconcile/unregistered-cancel", post({
                let cancels = cancels.clone();
                move || { let cancels = cancels.clone(); async move { cancels.fetch_add(1, Ordering::SeqCst); Json(json!({"recorded": true})) } }
            }))
            .route("/internal/watch-bot/order-reconcile/pending", get(move || { let pending = pending.clone(); async move { Json(pending) } }))
            .route("/internal/watch-bot/order-reconcile/ack", post({
                let acks = acks.clone();
                move || { let acks = acks.clone(); async move { acks.fetch_add(1, Ordering::SeqCst); Json(json!({"acked": true})) } }
            }))
            .with_state(());
        let _ = State::<()>;
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
        let base = format!("http://{}", listener.local_addr().unwrap());
        let server = tokio::spawn(async move { axum::serve(listener, app).await.unwrap() });
        let http = reqwest::Client::new();
        let client = ReconcileClient { http: &http, base: &base, user_id: "u", mode: "prod", provider: "kiwoom", profile: "prod" };

        assert_eq!(client.register(&json!({"operation_id":"x"})).await.unwrap_err(), "symbol_reconcile_locked");
        client.unregistered_cancel(&json!({"operation_id":"c"})).await.unwrap();
        assert_eq!(cancels.load(Ordering::SeqCst), 1);

        let job = || {
            let mut job: super::super::WatchBotPersistedJob = serde_json::from_value(json!({"config":{
                "id":"job","name":"job","strategy_name":"f","strategy_kind":"graph","enabled":true,"dry_run":false,
                "execution_provider":"kiwoom","execution_profile":"prod","market_session":"J",
                "signal_timeframe":"1d","stocks":[{"code":"005930"}]}})).unwrap();
            job.fills.push(owned_fill());
            job
        };
        // Persist failure: no ACK is ever sent.
        let mut failing = job();
        let result = client.pull_persist_ack("kr", &mut failing, &contract(), &costs(), WatchBotMoney::KRW,
            |_| async { Err::<u64, String>("저장 실패".into()) }).await;
        assert!(result.is_err());
        assert_eq!(acks.load(Ordering::SeqCst), 0);

        // Persist success: ACK carries the persisted revision, once per pull.
        let mut first = job();
        let (errors, revision) = client.pull_persist_ack("kr", &mut first, &contract(), &costs(), WatchBotMoney::KRW,
            |_| async { Ok(7u64) }).await.unwrap();
        assert!(errors.is_empty(), "{errors:?}");
        assert_eq!(revision, Some(7));
        assert_eq!(first.fills[0].quantity, 5);
        assert_eq!(acks.load(Ordering::SeqCst), 1);
        // Redelivery: nothing changes, so nothing is saved, but the ACK repeats.
        let (_, revision) = client.pull_persist_ack("kr", &mut first, &contract(), &costs(), WatchBotMoney::KRW,
            |_| async { panic!("no save expected") }).await.unwrap();
        assert_eq!(revision, None);
        assert_eq!(first.fills[0].quantity, 5);
        assert_eq!(acks.load(Ordering::SeqCst), 2);
        server.abort();
        let _ = std::fs::remove_dir_all(&root);
    }
}
