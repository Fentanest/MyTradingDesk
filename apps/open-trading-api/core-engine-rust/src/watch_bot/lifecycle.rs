use chrono::Utc;

use super::sizing::affordable_quantity_for_cash;
use super::{
    JobExecutionCostSettings, OrderDecision, Side, WatchBotEvent, WatchBotJobRuntime,
    WatchBotPersistedJob, WatchBotStockRuntime, MAX_EVENTS_PER_JOB,
};

pub(super) fn set_runtime_checkpoint(
    runtime: &mut WatchBotJobRuntime,
    phase: impl Into<String>,
    message: impl Into<String>,
) {
    runtime.last_checkpoint_at = Some(now_rfc3339());
    runtime.last_checkpoint_phase = Some(phase.into());
    runtime.last_checkpoint_message = Some(message.into());
}

fn is_retryable_block_status(status: &str) -> bool {
    matches!(status, "cash_blocked" | "limit_blocked")
}

pub(super) fn clear_retryable_block_state(job: &mut WatchBotPersistedJob) -> bool {
    let mut cleared = false;
    for row in &mut job.stocks {
        if row
            .last_order_status
            .as_deref()
            .map(is_retryable_block_status)
            .unwrap_or(false)
        {
            clear_retryable_block_state_for_row(
                row,
                "수동 재실행 전에 retry 가능 block 상태를 해제했습니다.",
            );
            cleared = true;
        }
    }
    cleared
}

fn clear_retryable_block_state_for_row(row: &mut WatchBotStockRuntime, message: &str) {
    row.last_attempt_at = None;
    row.last_processed_signal_key = None;
    row.last_order_status = Some("retry_ready".to_string());
    row.last_order_message = Some(message.to_string());
}

pub(super) fn record_blocked_attempt(
    row: &mut WatchBotStockRuntime,
    signal_label: &str,
    status: &str,
    message: &str,
) {
    row.last_attempt_at = Some(now_rfc3339());
    row.last_order_action = Some(signal_label.to_string());
    row.last_order_status = Some(status.to_string());
    row.last_order_message = Some(message.to_string());
}

pub(super) fn maybe_clear_retryable_block_state(
    row: &mut WatchBotStockRuntime,
    decision: &OrderDecision,
    cash_balance: u64,
    market_price: u64,
    settings: &JobExecutionCostSettings,
    dry_run: bool,
) -> bool {
    let Some(status) = row.last_order_status.as_deref() else {
        return false;
    };
    if !is_retryable_block_status(status) {
        return false;
    }

    let should_clear = match status {
        "cash_blocked" => match decision {
            OrderDecision::Ready { side, .. } if dry_run && matches!(side, Side::Buy) => {
                affordable_quantity_for_cash(cash_balance, market_price, settings) > 0
            }
            OrderDecision::Blocked { .. } => false,
            _ => true,
        },
        "limit_blocked" => !matches!(decision, OrderDecision::Blocked { .. }),
        _ => false,
    };

    if !should_clear {
        return false;
    }

    let message = match status {
        "cash_blocked" => "가용 현금이 회복되어 이번 틱에서 BUY 재시도를 진행합니다.",
        "limit_blocked" => "한도/비중 제약이 해제되어 이번 틱에서 진입 재시도를 진행합니다.",
        _ => "재시도 가능한 block 상태가 해제되었습니다.",
    };
    clear_retryable_block_state_for_row(row, message);
    true
}

pub(super) fn push_event(events: &mut Vec<WatchBotEvent>, event: WatchBotEvent) {
    events.insert(0, event);
    if events.len() > MAX_EVENTS_PER_JOB {
        events.truncate(MAX_EVENTS_PER_JOB);
    }
}

pub(super) fn new_event(
    kind: &str,
    level: &str,
    stock_code: Option<&str>,
    stock_name: Option<&str>,
    message: String,
    dry_run: bool,
    order_id: Option<String>,
) -> WatchBotEvent {
    WatchBotEvent {
        id: format!("evt_{}", Utc::now().timestamp_millis()),
        timestamp: now_rfc3339(),
        level: level.to_string(),
        kind: kind.to_string(),
        stock_code: stock_code.map(|value| value.to_string()),
        stock_name: stock_name.map(|value| value.to_string()),
        action: None,
        message,
        dry_run,
        order_id,
    }
}

pub(super) fn now_rfc3339() -> String {
    Utc::now().to_rfc3339()
}
