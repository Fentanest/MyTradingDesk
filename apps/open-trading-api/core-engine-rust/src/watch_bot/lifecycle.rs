use std::collections::BTreeMap;

use chrono::Utc;

use super::sizing::affordable_quantity_for_cash;
use super::{
    JobExecutionCostSettings, OrderDecision, Side, WatchBotBlockRecord, WatchBotEvent, WatchBotJobRuntime,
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
                "수동 재실행 전에 다시 시도할 수 있는 차단 상태를 풀었습니다.",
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
        "cash_blocked" => "가용 현금이 회복되어 이번 시세에서 매수를 다시 시도합니다.",
        "limit_blocked" => "한도·비중 제약이 풀려 이번 시세에서 진입을 다시 시도합니다.",
        _ => "다시 시도할 수 있는 차단 상태가 풀렸습니다.",
    };
    clear_retryable_block_state_for_row(row, message);
    true
}

pub(super) const MAX_RECENT_BLOCKS_PER_SYMBOL: usize = 10;

/// Explicit allow-list of blocked/rejected/unconfirmed order-attempt statuses.
/// Normal or pending states (submitted, filled, approval_pending, ...) are not recorded.
pub(super) fn is_recorded_block_status(status: &str) -> bool {
    matches!(
        status,
        "limit_blocked"
            | "overseas_equity_unconfirmed"
            | "protective_price_unavailable"
            | "cost_unconfirmed"
            | "account_unconfirmed"
            | "cash_blocked"
            | "buy_halted"
            | "stale_candles"
            | "venue_capability"
            | "venue_quality"
            | "orderbook_session_blocked"
            | "orderbook_quality"
            | "order_capability_blocked"
            | "stale_quote"
            | "us_exact_route_missing"
            | "us_session_closed"
            | "kis_session_blocked"
            | "rejected"
            | "not_sent"
            | "submission_unknown"
            | "broker_stop_reconciliation_blocked"
            | "broker_stop_protection_gap"
            | "broker_stop_type_mismatch"
            | "broker_stop_cancel_unconfirmed"
            | "broker_stop_rejected"
            | "broker_stop_not_sent"
            | "broker_stop_submission_unknown"
    ) || status.starts_with("n18_")
}

pub(super) fn record_stock_block_transition(
    map: &mut BTreeMap<String, Vec<WatchBotBlockRecord>>,
    prev: Option<&WatchBotStockRuntime>,
    next: &WatchBotStockRuntime,
) {
    let Some(status) = next.last_order_status.as_deref() else {
        return;
    };
    if !is_recorded_block_status(status) {
        return;
    }
    if let Some(prev) = prev {
        if (&prev.last_order_status, &prev.last_attempt_at, &prev.last_order_message)
            == (&next.last_order_status, &next.last_attempt_at, &next.last_order_message)
        {
            return;
        }
    }
    let key = next.code.trim().to_ascii_uppercase();
    if key.is_empty() {
        return;
    }
    let signal_label = next.last_order_action.as_deref().unwrap_or("");
    let message = next.last_order_message.as_deref().unwrap_or("");
    // Broker-stop paths never refresh last_attempt_at; an unchanged (old) attempt
    // time is not when this block happened.
    let attempt_changed = prev.and_then(|p| p.last_attempt_at.as_deref()) != next.last_attempt_at.as_deref();
    let ts = match (&next.last_attempt_at, attempt_changed) {
        (Some(at), true) => at.clone(),
        _ => now_rfc3339(),
    };
    let entries = map.entry(key).or_default();
    match entries.first_mut() {
        Some(first) if first.signal_label == signal_label && first.status == status => {
            first.count = first.count.saturating_add(1);
            first.timestamp = ts;
            first.message = message.to_string();
        }
        _ => {
            entries.insert(
                0,
                WatchBotBlockRecord {
                    timestamp: ts.clone(),
                    first_seen_at: ts,
                    count: 1,
                    signal_label: signal_label.to_string(),
                    status: status.to_string(),
                    message: message.to_string(),
                },
            );
            entries.truncate(MAX_RECENT_BLOCKS_PER_SYMBOL);
        }
    }
}

pub(super) fn record_cycle_block_transitions(
    current: &WatchBotPersistedJob,
    updated: &mut WatchBotPersistedJob,
) {
    let live: std::collections::BTreeSet<String> = updated
        .stocks
        .iter()
        .map(|row| row.code.trim().to_ascii_uppercase())
        .collect();
    updated
        .runtime
        .recent_blocks_by_symbol
        .retain(|key, _| live.contains(key));
    let WatchBotPersistedJob { stocks, runtime, .. } = updated;
    for next in stocks.iter() {
        let prev = current
            .stocks
            .iter()
            .find(|row| row.code.eq_ignore_ascii_case(&next.code));
        record_stock_block_transition(&mut runtime.recent_blocks_by_symbol, prev, next);
    }
}

pub(super) fn push_event(events: &mut Vec<WatchBotEvent>, event: WatchBotEvent) {
    events.insert(0, event);
    if events.len() > MAX_EVENTS_PER_JOB {
        events.truncate(MAX_EVENTS_PER_JOB);
    }
}

static PENDING_TOKEN: std::sync::atomic::AtomicU64 = std::sync::atomic::AtomicU64::new(0);
static EVENT_SEQ: std::sync::atomic::AtomicU64 = std::sync::atomic::AtomicU64::new(0);

/// 저장 직전, 아직 순번이 없는 새 이벤트에 단조 증가 순번과 최종 ID 를 부여한다. 순번을 생성 시점이 아닌
/// 커밋 시점에 매겨야 먼저 만들어진 이벤트가 나중에 저장돼도 알림 커서 아래로 떨어지지 않는다.
pub(super) fn assign_pending_event_seqs(workspace: &mut super::model::WatchBotWorkspaceFile) {
    for job in &mut workspace.jobs {
        // 목록은 최신순이므로 거꾸로 돌면 생성 순서대로 순번이 커진다.
        for event in job.events.iter_mut().rev().filter(|e| e.needs_seq) {
            let seq = next_event_seq();
            event.seq = Some(seq);
            event.id = format!("evt_{}_{}", seq, Utc::now().timestamp_millis());
            event.needs_seq = false;
        }
    }
}

/// 평가 사본(`updated`)이 이미 저장된 자기 이벤트를 다시 들고 오면, 저장본이 받은 순번·ID 를 그대로 이어받는다
/// (다시 저장될 때 새 순번이 매겨져 알림이 중복되는 것을 막는다).
pub(super) fn adopt_assigned_event_seqs(current: &[WatchBotEvent], updated: &mut [WatchBotEvent]) {
    for event in updated.iter_mut().filter(|e| e.needs_seq && e.pending_token != 0) {
        if let Some(stored) = current.iter().find(|c| !c.needs_seq && c.pending_token == event.pending_token) {
            event.seq = stored.seq;
            event.id = stored.id.clone();
            event.needs_seq = false;
        }
    }
}

/// 프로세스 단조 증가 이벤트 순번. 로드 시 기존 최대 순번으로 시드(`seed_event_seq`)한다.
pub(super) fn next_event_seq() -> u64 {
    EVENT_SEQ.fetch_add(1, std::sync::atomic::Ordering::SeqCst) + 1
}

pub(super) fn current_event_seq() -> u64 {
    EVENT_SEQ.load(std::sync::atomic::Ordering::SeqCst)
}

pub(super) fn seed_event_seq(max_seen: u64) {
    EVENT_SEQ.fetch_max(max_seen, std::sync::atomic::Ordering::SeqCst);
}

impl WatchBotEvent {
    pub(super) fn alert(mut self, kind: &str) -> Self {
        self.alert_kind = Some(kind.to_string());
        self
    }
    pub(super) fn with_fill(mut self, price: Option<f64>, quantity: Option<u64>) -> Self {
        self.price = price;
        self.quantity = quantity;
        self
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
    let token = PENDING_TOKEN.fetch_add(1, std::sync::atomic::Ordering::SeqCst) + 1;
    WatchBotEvent {
        id: format!("evt_pending_{}_{}", token, Utc::now().timestamp_millis()),
        seq: None,
        needs_seq: true,
        pending_token: token,
        alert_kind: None,
        job_id: None,
        job_name: None,
        price: None,
        quantity: None,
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

#[cfg(test)]
mod block_history_tests {
    use super::*;
    use serde_json::json;

    fn job() -> WatchBotPersistedJob {
        serde_json::from_value(json!({"config":{"id":"j","name":"j","strategy_name":"fixture"}})).unwrap()
    }
    fn row(code: &str, status: &str, at: &str, message: &str) -> WatchBotStockRuntime {
        WatchBotStockRuntime {
            code: code.into(),
            last_order_action: Some("BUY".into()),
            last_order_status: Some(status.into()),
            last_attempt_at: Some(at.into()),
            last_order_message: Some(message.into()),
            ..Default::default()
        }
    }

    #[test]
    fn allow_list_excludes_normal_and_pending_states() {
        for ok in ["rejected", "not_sent", "submission_unknown", "stale_candles", "n18_policy_unavailable", "broker_stop_rejected", "broker_stop_not_sent", "broker_stop_submission_unknown"] {
            assert!(is_recorded_block_status(ok), "{ok}");
        }
        for no in ["submitted", "filled", "simulated_fill", "approval_pending", "broker_stop_submission_pending", "retry_ready", "canceled", "cancelled"] {
            assert!(!is_recorded_block_status(no), "{no}");
        }
    }

    #[test]
    fn merge_by_label_and_status_caps_and_ignores_unchanged() {
        let mut map = BTreeMap::new();
        let first = row("005930", "stale_candles", "t1", "a");
        record_stock_block_transition(&mut map, None, &first);
        record_stock_block_transition(&mut map, Some(&first), &first);
        assert_eq!(map["005930"][0].count, 1);
        let second = row("005930", "stale_candles", "t2", "b");
        record_stock_block_transition(&mut map, Some(&first), &second);
        let e = &map["005930"];
        assert_eq!((e.len(), e[0].count, e[0].timestamp.as_str(), e[0].first_seen_at.as_str(), e[0].message.as_str()), (1, 2, "t2", "t1", "b"));
        for i in 0..15 {
            let next = row("005930", &format!("n18_x{i}"), &format!("u{i}"), "m");
            record_stock_block_transition(&mut map, None, &next);
        }
        assert_eq!(map["005930"].len(), MAX_RECENT_BLOCKS_PER_SYMBOL);
        let pending = row("005930", "approval_pending", "z", "m");
        record_stock_block_transition(&mut map, None, &pending);
        assert_eq!(map["005930"][0].status, "n18_x14");
    }

    #[test]
    fn intermediate_save_history_survives_final_commit_and_deleted_symbols_pruned() {
        let mut ws = super::super::workspace::empty_workspace("u", "vps", "dry-run");
        let mut stored = job();
        stored.stocks.push(row("005930", "approval_pending", "t0", "m"));
        stored.stocks.push(row("AAPL", "approval_pending", "t0", "m"));
        stored.runtime.recent_blocks_by_symbol.insert(
            "GONE".into(),
            vec![WatchBotBlockRecord { timestamp: "t".into(), first_seen_at: "t".into(), count: 1, signal_label: "BUY".into(), status: "rejected".into(), message: "m".into() }],
        );
        ws.jobs.push(stored.clone());
        let mut updated = stored.clone();
        updated.stocks[0] = row("005930", "rejected", "t1", "거절");
        // Intermediate save of a clone records the rejection.
        super::super::workspace::replace_workspace_job_if_revision_matches(&mut ws, 0, updated.clone()).unwrap();
        let rev = ws.jobs[0].runtime.state_revision;
        assert_eq!(ws.jobs[0].runtime.recent_blocks_by_symbol["005930"][0].count, 1);
        // Final commit of the original snapshot must neither drop nor duplicate it.
        super::super::workspace::replace_workspace_job_if_revision_matches(&mut ws, rev, updated).unwrap();
        let map = &ws.jobs[0].runtime.recent_blocks_by_symbol;
        assert_eq!(map["005930"].len(), 1);
        assert_eq!(map["005930"][0].count, 1);
        assert!(!map.contains_key("GONE"));
    }

    #[test]
    fn unchanged_old_attempt_time_is_not_used_as_block_time() {
        let old = "2026-01-01T00:00:00Z";
        let prev = row("005930", "approval_pending", old, "m");
        let next = row("005930", "broker_stop_protection_gap", old, "공백");
        let mut map = BTreeMap::new();
        record_stock_block_transition(&mut map, Some(&prev), &next);
        let first = map["005930"][0].clone();
        assert_ne!(first.timestamp, old);
        assert_ne!(first.first_seen_at, old);
        let changed = row("005930", "broker_stop_protection_gap", old, "공백 변경");
        record_stock_block_transition(&mut map, Some(&next), &changed);
        let e = &map["005930"][0];
        assert_eq!(e.count, 2);
        assert!(e.timestamp >= e.first_seen_at);
        assert_ne!(e.timestamp, old);
    }

    #[test]
    fn every_last_order_status_literal_is_recorded_or_explicitly_non_blocking() {
        const NON_BLOCKING: [&str; 8] = ["submitted", "filled", "simulated_fill", "approval_pending", "broker_stop_submission_pending", "retry_ready", "canceled", "cancelled"];
        let sources = [
            include_str!("broker_stop.rs"),
            include_str!("broker_stop_intent.rs"),
            include_str!("protect_ledger.rs"),
            include_str!("evaluation.rs"),
            include_str!("lifecycle.rs"),
        ];
        let mut checked = 0;
        for source in sources {
            for (start, _) in source.match_indices("last_order_status = Some(\"") {
                let rest = &source[start + "last_order_status = Some(\"".len()..];
                let literal = &rest[..rest.find('"').unwrap()];
                let recorded = is_recorded_block_status(literal);
                let non_blocking = NON_BLOCKING.contains(&literal);
                assert!(recorded != non_blocking, "status literal not in exactly one list: {literal}");
                checked += 1;
            }
        }
        assert!(checked >= 3, "too few literals scanned: {checked}");
    }

    #[test]
    fn ownership_sync_does_not_touch_history() {
        let mut j = job();
        j.runtime.recent_blocks_by_symbol.insert("005930".into(), vec![WatchBotBlockRecord { timestamp: "t".into(), first_seen_at: "t".into(), count: 3, signal_label: "BUY".into(), status: "rejected".into(), message: "m".into() }]);
        let before = j.runtime.recent_blocks_by_symbol.clone();
        super::super::ownership::sync_job_runtime(&mut j, "");
        assert_eq!(j.runtime.recent_blocks_by_symbol, before);
    }

    #[test]
    fn evaluation_block_status_literals_are_all_recorded() {
        let source = include_str!("evaluation.rs");
        let mut checked = 0;
        for (start, _) in source.match_indices("record_blocked_attempt(") {
            let body = &source[start + "record_blocked_attempt(".len()..];
            let mut depth = 1;
            let mut end = body.len();
            for (i, c) in body.char_indices() {
                match c {
                    '(' => depth += 1,
                    ')' => { depth -= 1; if depth == 0 { end = i; break; } }
                    _ => {}
                }
            }
            for part in body[..end].split('"').skip(1).step_by(2) {
                if !part.is_empty() && part.chars().all(|c| c.is_ascii_lowercase() || c.is_ascii_digit() || c == '_') {
                    assert!(is_recorded_block_status(part), "unrecorded block status literal: {part}");
                    checked += 1;
                }
            }
        }
        assert!(checked >= 8, "drift test matched too few literals: {checked}");
    }
}
