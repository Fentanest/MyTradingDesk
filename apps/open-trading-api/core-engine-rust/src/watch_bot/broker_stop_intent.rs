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
        parent_stop_order_id: child.order_id.clone(),
        broker_org_no: child.broker_org_no.clone(),
        ..Default::default()
    };
    fills.insert(0, ledger);
}

impl WatchBotManager {
    /// The production branch and fake-server test call this same send boundary.
    #[allow(clippy::too_many_arguments)]
    pub(super) async fn submit_broker_stop_child<F>(
        &self,
        scope: &Scope<'_>,
        expected_revision: u64,
        row: &mut WatchBotStockRuntime,
        quantity: u64,
        price: u64,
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
        if quantity == 0 || price == 0 || row.broker_stop_order_no.is_some() {
            return Err("보호 주문 수량·가격 미확인".into());
        }
        let mut child = WatchBotBrokerStopIntent {
            id: format!("{}:broker-stop", scope.parent_intent_id),
            created_at: now_rfc3339(),
            quantity,
            trigger_price: price,
            limit_price: price,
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
                    && previous.limit_price == child.limit_price => {}
            _ => return Err("이미 기록된 보호 주문 시도를 다시 전송하지 않습니다".into()),
        }
        fill.broker_stop_intent = Some(child.clone());
        let mut projection = row.clone();
        project(&mut projection, child);
        add_accepted_sell_ledger(&mut job.fills, scope.parent_intent_id, child);
        if let Some(stored) = job
            .stocks
            .iter_mut()
            .find(|stored| stored.code.eq_ignore_ascii_case(&row.code))
        {
            project(stored, child);
        } else {
            job.stocks.push(projection.clone());
        }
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
