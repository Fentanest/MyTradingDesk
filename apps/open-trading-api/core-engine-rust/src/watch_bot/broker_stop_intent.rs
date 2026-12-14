//! Broker stop submission uses the existing workspace owner/CAS/fsync boundary.
//! Persist before polling the send future; pending/unknown is never retried.
use super::model::{WatchBotBrokerStopIntent, WatchBotBrokerStopState as State};
use super::*;

pub(super) struct Scope<'a> {
    pub data_root: &'a str,
    pub user_id: &'a str,
    pub mode: &'a str,
    pub workspace_kind: &'a str,
    pub job_id: &'a str,
    pub parent_intent_id: &'a str,
}

fn project(row: &mut WatchBotStockRuntime, child: &WatchBotBrokerStopIntent) {
    let (status, message) = match child.state {
        State::Pending => ("broker_stop_submission_pending", "보호 주문 접수 확인 중"),
        State::SubmissionUnknown => (
            "broker_stop_submission_unknown",
            "보호 주문 접수 미확인 · 추가 주문 보류",
        ),
        State::Submitted => ("submitted", "보호 주문 접수"),
        State::Rejected => ("broker_stop_rejected", "보호 주문 거절 · 감시형 손절 유지"),
        State::NotSent => (
            "broker_stop_not_sent",
            "보호 주문 전송 안 됨 · 감시형 손절 유지",
        ),
    };
    if child.state == State::Submitted {
        row.broker_stop_order_no = child.order_id.clone();
        row.broker_stop_org_no = child.broker_org_no.clone();
    }
    row.last_order_status = Some(status.into());
    row.last_order_message = Some(message.into());
}

pub(super) fn add_accepted_sell_ledger(
    fills: &mut Vec<WatchBotFill>,
    parent_id: &str,
    child: &WatchBotBrokerStopIntent,
) {
    if child.state != State::Submitted || fills.iter().any(|fill| fill.id == child.id) {
        return;
    }
    let Some(parent) = fills.iter().find(|fill| fill.client_intent_id.as_deref() == Some(parent_id)) else {
        return;
    };
    let ledger = WatchBotFill {
        id: child.id.clone(),
        client_intent_id: Some(child.id.clone()),
        timestamp: child.created_at.clone(),
        provider: parent.provider.clone(),
        profile: parent.profile.clone(),
        account: parent.account.clone(),
        stock_code: parent.stock_code.clone(),
        stock_name: parent.stock_name.clone(),
        side: "SELL".into(),
        price: child.limit_price,
        submitted_quantity: Some(child.quantity),
        remaining_quantity: Some(child.quantity),
        reconciliation_status: Some("submitted".into()),
        is_broker_stop_ledger: true,
        // §7.2: the existing fill/dedupe path matches on the broker order id.
        // The stop number is the accounting identity until a separate executed
        // child is proven; `parent_stop_order_id` keeps that link explicit.
        order_id: child.order_id.clone(),
        parent_stop_order_id: child.order_id.clone(),
        broker_org_no: child.broker_org_no.clone(),
        ..Default::default()
    };
    fills.insert(0, ledger);
}

impl WatchBotManager {
    /// T8: an unresolved initial stop submission is never followed by a second
    /// stop. The gateway reconcile observation is re-decided by the Rust
    /// contract; a broker-side normal-limit acceptance is exposed as a type
    /// mismatch instead of being promoted to protection.
    #[allow(clippy::too_many_arguments)]
    pub(super) fn apply_submission_observation(
        job: &mut WatchBotPersistedJob,
        row: &mut WatchBotStockRuntime,
        parent_intent_id: &str,
        operation: &str,
        scope: &str,
        observation: &super::model::broker_stop::Observation,
        money: WatchBotMoney,
        costs: &super::cost_schedule::JobCostPolicy,
    ) -> Result<bool, String> {
        if observation.input.operation_id != operation
            || observation.input.expected_scope != scope
            || observation.input.operation != "stop_new"
            || observation.symbol != row.code
        {
            return Ok(false);
        }
        let path = crate::calendar_contract::contract_dir().join("order-reconcile-v1.json");
        let raw = std::fs::read(path).map_err(|_| "주문 대사 계약을 읽을 수 없습니다".to_string())?;
        let contract: core_engine_rust::order_reconcile::Contract =
            serde_json::from_slice(&raw).map_err(|_| "주문 대사 계약 형식 오류".to_string())?;
        if core_engine_rust::order_reconcile::decide(&contract, &observation.input)
            != observation.decision
        {
            return Err("보호 주문 판정 불일치 · 적용 거부".into());
        }
        let Some(parent_index) = job
            .fills
            .iter()
            .position(|fill| fill.client_intent_id.as_deref() == Some(parent_intent_id))
        else {
            return Ok(false);
        };
        let Some(child) = job.fills[parent_index]
            .broker_stop_intent
            .clone()
            .filter(|child| child.unresolved())
        else {
            return Ok(false);
        };
        if child.id != operation {
            return Ok(false);
        }
        if observation.decision.status != "confirmed" {
            // A normal/limit acceptance or other unproven type is a mismatch,
            // not protection. The intent stays unresolved and no resend occurs.
            if observation.decision.reason == "stop_type_unverified" {
                let changed = row.last_order_status.as_deref() != Some("broker_stop_type_mismatch");
                row.last_order_status = Some("broker_stop_type_mismatch".into());
                row.last_order_message = Some("보호 주문 유형 불일치 · 확인 필요".into());
                return Ok(changed);
            }
            return Ok(false);
        }
        if !observation.input.stop_verified {
            return Ok(false);
        }
        let order_no = observation.order_no.trim();
        if order_no.is_empty() || child.state == State::Submitted {
            return Ok(false);
        }
        let mut submitted = child.clone();
        submitted.state = State::Submitted;
        submitted.order_id = Some(order_no.to_string());
        submitted.broker_org_no = (!observation.organization_no.trim().is_empty())
            .then(|| observation.organization_no.clone());
        let parent = job.fills[parent_index].clone();
        project(row, &submitted);
        job.fills[parent_index].broker_stop_intent = Some(submitted.clone());
        add_accepted_sell_ledger(&mut job.fills, parent_intent_id, &submitted);
        // A fill already reported by the observation is applied once through
        // the existing cumulative dedupe; a repeat is a no-op.
        if let Some(filled) = observation.filled_qty.filter(|quantity| *quantity > 0) {
            if let Some(gross) = observation.cumulative_amount.filter(|amount| *amount > 0) {
                let mut event = super::WatchBotRuntimeEventEnvelope {
                    kind: "order_fill".into(),
                    provider: parent.provider.clone(),
                    profile: parent.profile.clone(),
                    account: parent.account.clone(),
                    market: if money.is_us() { "us" } else { "kr" }.into(),
                    symbol: row.code.clone(),
                    order_id: Some(order_no.to_string()),
                    fill_id: Some(format!("reconcile:{order_no}:{filled}")),
                    side: Some("SELL".into()),
                    fill_qty: Some(filled),
                    fill_price: Some(money.to_display(gross / filled)),
                    event_at: super::lifecycle::now_rfc3339(),
                    received_at: super::lifecycle::now_rfc3339(),
                    source: "order-reconcile".into(),
                    ..WatchBotRuntimeEventEnvelope::default()
                };
                event
                    .data
                    .insert("order_date".into(), serde_json::Value::from(observation.trading_date.clone()));
                event
                    .data
                    .insert("cumulative_filled_qty".into(), serde_json::Value::from(filled));
                event
                    .data
                    .insert("cumulative_filled_amount".into(), serde_json::Value::from(gross));
                super::reconcile::apply_runtime_fill_event(&mut job.fills, &event, costs, money)?;
            }
        }
        Ok(true)
    }

    /// The production branch and fake-server test call this same send boundary.
    #[allow(clippy::too_many_arguments)]
    pub(super) async fn submit_broker_stop_child<F>(
        &self,
        scope: &Scope<'_>,
        expected_revision: u64,
        row: &mut WatchBotStockRuntime,
        quantity: u64,
        (trigger, price): (u64, u64),
        venue: &str,
        send: F,
    ) -> Result<
        (
            u64,
            WatchBotBrokerStopIntent,
            Result<(String, String), String>,
        ),
        String,
    >
    where
        F: std::future::Future<Output = Result<(String, String), String>>,
    {
        if quantity == 0 || price == 0 || trigger < price || row.broker_stop_order_no.is_some() {
            return Err("보호 주문 수량·가격 미확인".into());
        }
        let mut child = WatchBotBrokerStopIntent {
            id: format!("{}:broker-stop", scope.parent_intent_id),
            created_at: now_rfc3339(),
            quantity,
            trigger_price: trigger,
            limit_price: price,
            venue: venue.to_string(),
            state: State::Pending,
            order_id: None,
            broker_org_no: None,
            response: None,
        };
        let revision = self
            .persist_broker_stop_child(scope, expected_revision, row, &child)
            .await?;
        project(row, &child);
        let result = send.await;
        match &result {
            Ok((id, org)) => {
                child.state = State::Submitted;
                child.order_id = Some(id.clone());
                child.broker_org_no = (!org.is_empty()).then(|| org.clone());
            }
            Err(error) => {
                child.state = match super::order_outcome::error_outcome(error) {
                    super::order_outcome::Outcome::Rejected(_) => State::Rejected,
                    super::order_outcome::Outcome::NotSent => State::NotSent,
                    _ => State::SubmissionUnknown,
                };
                child.response = crate::n18_order_guard::strict_json(error.as_bytes()).ok();
            }
        }
        project(row, &child);
        let revision = self
            .persist_broker_stop_child(scope, revision, row, &child)
            .await?;
        Ok((revision, child, result))
    }

    async fn persist_broker_stop_child(
        &self,
        scope: &Scope<'_>,
        expected_revision: u64,
        row: &WatchBotStockRuntime,
        child: &WatchBotBrokerStopIntent,
    ) -> Result<u64, String> {
        let key = workspace_key(scope.user_id, scope.mode, scope.workspace_kind);
        let mut guard = self.inner.lock().await;
        let workspace = available_workspace_mut(
            &mut guard,
            &key,
            scope.user_id,
            scope.mode,
            scope.workspace_kind,
        )?;
        let durable_snapshot = workspace.clone();
        let job = workspace
            .jobs
            .iter_mut()
            .find(|job| job.config.id == scope.job_id)
            .ok_or_else(|| "작업을 찾을 수 없습니다".to_string())?;
        let current_revision = job.runtime.state_revision;
        if child.state == State::Pending && current_revision != expected_revision {
            return Err(super::workspace::STALE_JOB_COMMIT_PREFIX.into());
        }
        let fill = job
            .fills
            .iter_mut()
            .find(|fill| fill.client_intent_id.as_deref() == Some(scope.parent_intent_id))
            .ok_or_else(|| "보호 주문의 진입 의도를 찾지 못했습니다".to_string())?;
        if fill.dry_run
            || fill.side != "BUY"
            || fill.order_id.as_deref().is_none_or(|id| id.is_empty())
            || !fill.stock_code.eq_ignore_ascii_case(&row.code)
            || child.id != format!("{}:broker-stop", scope.parent_intent_id)
        {
            return Err("보호 주문의 소유·진입 주문을 확인하지 못했습니다".into());
        }
        match (&fill.broker_stop_intent, child.state) {
            (None, State::Pending) => {}
            (Some(previous), next)
                if previous.state == State::Pending
                    && next != State::Pending
                    && previous.id == child.id
                    && previous.created_at == child.created_at
                    && previous.quantity == child.quantity
                    && previous.trigger_price == child.trigger_price
                    && previous.limit_price == child.limit_price
                    && previous.venue == child.venue => {}
            _ => return Err("이미 기록된 보호 주문 시도를 다시 전송하지 않습니다".into()),
        }
        fill.broker_stop_intent = Some(child.clone());
        let mut projection = row.clone();
        project(&mut projection, child);
        add_accepted_sell_ledger(&mut job.fills, scope.parent_intent_id, child);
        let mut prev_row = None;
        if let Some(stored) = job
            .stocks
            .iter_mut()
            .find(|stored| stored.code.eq_ignore_ascii_case(&row.code))
        {
            prev_row = Some(stored.clone());
            project(stored, child);
        } else {
            job.stocks.push(projection.clone());
        }
        super::lifecycle::record_stock_block_transition(
            &mut job.runtime.recent_blocks_by_symbol,
            prev_row.as_ref(),
            &projection,
        );
        if child.unresolved() {
            job.runtime.last_error = child.response.as_ref().map(serde_json::Value::to_string);
        }
        set_runtime_checkpoint(
            &mut job.runtime,
            projection.last_order_status.as_deref().unwrap(),
            projection.last_order_message.as_deref().unwrap(),
        );
        let revision = touch_workspace_job(workspace, scope.job_id)?;
        workspace.updated_at = now_rfc3339();
        save_workspace_file_or_restore(scope.data_root, workspace, durable_snapshot)?;
        if current_revision != expected_revision {
            return Err(super::workspace::STALE_JOB_COMMIT_PREFIX.into());
        }
        Ok(revision)
    }
}

#[cfg(test)]
#[path = "broker_stop_intent_tests.rs"]
mod tests;
