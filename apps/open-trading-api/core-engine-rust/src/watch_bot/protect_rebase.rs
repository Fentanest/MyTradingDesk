//! Operator-only cursor rebase; no automatic skip and no client-provided cursor.
use super::*;
use super::model::{ProtectRebaseRecord, ProtectRebaseRequest};

#[allow(clippy::too_many_arguments)]
pub(super) fn apply(job: &mut WatchBotPersistedJob, code: &str, bars: &[crate::history_cache::Bar], expected: &[(i64, i64)], reason: &str, operator: &str, now: chrono::DateTime<Utc>) -> Result<(), String> {
    if reason.trim().is_empty() { return Err("보호 추적 재기준 사유가 필요합니다".into()); }
    let row = job.stocks.iter_mut().find(|r| r.code.eq_ignore_ascii_case(code)).ok_or("종목을 찾을 수 없습니다")?;
    let gap = row.protect.gap.as_ref().ok_or("protect_gap 보류 중인 종목만 재기준할 수 있습니다")?;
    let first = bars.iter().filter(|b| b.state == crate::candle_expectations::PeriodState::Closed
        && b.settlement_at <= now.timestamp() && b.candle.ts >= gap.from_ts
        && row.protect.cursor_ts.is_none_or(|ts| b.candle.ts > ts)
        && expected.iter().any(|&(ts, end)| ts == b.candle.ts && end <= now.timestamp()))
        .min_by_key(|b| b.candle.ts).ok_or("재기준할 확보된 완성봉이 없습니다")?;
    let cursor = first.candle.ts.checked_sub(1).ok_or("invalid rebase cursor")?;
    row.protect_rebases.push(ProtectRebaseRecord { from_cursor_ts: row.protect.cursor_ts, to_cursor_ts: cursor, reason: reason.trim().into(), operator: operator.into(), at: now.to_rfc3339() });
    row.protect.cursor_ts = Some(cursor);
    row.protect.gap = None;
    row.last_order_message = Some(format!("보호 추적 재기준: {}", reason.trim()));
    if let Some(position) = job.ownership.positions.get_mut(&row.code) {
        position.runtime.protect = row.protect.clone();
        position.accounting.protect = row.protect.clone();
        position.runtime.protect_rebases = row.protect_rebases.clone();
        position.accounting.protect_rebases = row.protect_rebases.clone();
    }
    Ok(())
}

impl WatchBotManager {
    pub async fn rebase_protection(&self, state: Arc<EngineState>, request: ProtectRebaseRequest, job_id: &str, code: &str) -> Result<WatchBotPersistedJob, String> {
        if request.reason.trim().is_empty() { return Err("보호 추적 재기준 사유가 필요합니다".into()); }
        let key = workspace_key(&request.user_id, &request.mode, &request.workspace_kind);
        let mut candidate = {
            let mut guard = self.inner.lock().await;
            let workspace = available_workspace_mut(&mut guard, &key, &request.user_id, &request.mode, &request.workspace_kind)?;
            workspace.jobs.iter().find(|j| j.config.id == job_id).cloned().ok_or("작업을 찾을 수 없습니다")?
        };
        let row = candidate.stocks.iter().find(|r| r.code.eq_ignore_ascii_case(code)).ok_or("종목을 찾을 수 없습니다")?;
        let now = Utc::now();
        let (bars, expected) = input(&state, &candidate.config, row, now).await?;
        apply(&mut candidate, code, &bars, &expected, &request.reason, &request.user_id, now)?;
        let mut guard = self.inner.lock().await;
        let workspace = available_workspace_mut(&mut guard, &key, &request.user_id, &request.mode, &request.workspace_kind)?;
        let durable_snapshot = workspace.clone();
        let revision = candidate.runtime.state_revision;
        replace_workspace_job_if_revision_matches(workspace, revision, candidate)?;
        workspace.updated_at = now.to_rfc3339();
        save_workspace_file_or_restore(&state.data_root, workspace, durable_snapshot)?;
        Ok(workspace.jobs.iter().find(|j| j.config.id == job_id).unwrap().clone())
    }
}


async fn input(state: &EngineState, config: &WatchBotJobConfig, row: &WatchBotStockRuntime, now: chrono::DateTime<Utc>) -> Result<(Vec<crate::history_cache::Bar>, Vec<(i64, i64)>), String> {
    let gap = row.protect.gap.as_ref().ok_or("protect_gap 보류 중인 종목만 재기준할 수 있습니다")?;
    #[cfg(test)]
    if let Ok(input) = super::protect_ledger::TEST_HISTORY.try_with(|(bars, expected, _)| (bars.clone(), expected.clone())) {
        return Ok(input);
    }
    let response = super::history::fetch_from(state, &row.code, "self", &config.signal_timeframe, config.market_session.as_deref().unwrap_or_default(), now, 1,
        Some(tokio::time::Instant::now() + super::history::CYCLE_HISTORY_BUDGET), row.protect.cursor_ts).await?;
    if !response.verified || response.discarded { return Err("재기준 봉의 달력·공급원 검증을 확인할 수 없습니다".into()); }
    // The operator is skipping the unavailable prefix. Calendar validation
    // starts at the first available candidate, not inside the discarded gap.
    let first = response.bars.iter().filter(|b| b.candle.ts >= gap.from_ts
        && row.protect.cursor_ts.is_none_or(|cursor| b.candle.ts > cursor)
        && b.state == crate::candle_expectations::PeriodState::Closed && b.settlement_at <= now.timestamp())
        .min_by_key(|b| b.candle.ts).ok_or("재기준할 확보된 완성봉이 없습니다")?;
    let expected = super::protect_ledger::expected_slots(&state.data_root, &response.key, first.candle.ts, first.settlement_at)?;
    Ok((response.bars, expected))
}
