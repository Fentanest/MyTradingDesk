use super::analytics::{rebase_dry_run_job_for_starting_cash, refresh_dry_run_job_snapshots};
use super::api::{
    normalize_execution_profile, normalize_execution_provider, workspace_execution_profile,
};
use super::decision::resolved_job_execution_settings;
use super::lifecycle::{
    clear_retryable_block_state, new_event, now_rfc3339, push_event, set_runtime_checkpoint,
};
use super::workspace::{
    advance_workspace_job_revision_clock, normalize_mode_str, touch_all_workspace_jobs,
    touch_workspace_job,
};
use super::{
    resolve_job_money, WatchBotMoney, WatchBotPersistedJob, WatchBotWorkspaceFile,
    WorkspaceSettingsRequest, WATCH_BOT_WORKSPACE_KIND_DRY_RUN,
};

pub(super) fn delete_job_from_workspace(
    workspace: &mut WatchBotWorkspaceFile,
    job_id: &str,
) -> Result<(), String> {
    let job = workspace
        .jobs
        .iter()
        .find(|job| job.config.id == job_id)
        .ok_or_else(|| format!("job not found: {job_id}"))?;
    super::ownership::validate_job_deletion(job)?;
    let before = workspace.jobs.len();
    workspace.jobs.retain(|job| job.config.id != job_id);
    if workspace.jobs.len() == before {
        return Err(format!("job not found: {job_id}"));
    }
    advance_workspace_job_revision_clock(workspace);
    workspace.updated_at = now_rfc3339();
    Ok(())
}

pub(super) fn start_job_in_workspace(
    workspace: &mut WatchBotWorkspaceFile,
    mode: &str,
    job_id: &str,
    live_confirmed: bool,
) -> Result<WatchBotPersistedJob, String> {
    let job_index = workspace
        .jobs
        .iter()
        .position(|job| job.config.id == job_id)
        .ok_or_else(|| format!("job not found: {job_id}"))?;
    if normalize_mode_str(mode) == "prod"
        && !workspace.jobs[job_index].config.dry_run
        && !live_confirmed
    {
        return Err("실전 자동매매 시작에는 live_confirmed=true 확인이 필요합니다".to_string());
    }
    {
        let job = &mut workspace.jobs[job_index];
        super::market::validate_config_market_session(&job.config)?;
        if job.config.execution_provider == "ls"
            && !super::resolve_job_money(&job.config.stocks)?.is_us()
        {
            super::gateway::validate_ls_venue_policy(
                job.config.market_session.as_deref(),
                &job.config.execution_policy,
            )?;
        }
        let was_enabled = job.config.enabled;
        // Context issuance is part of the same typed/durable transition as the
        // accepted start. Validation above is deliberately side-effect free.
        super::observation::explicit_start(
            job,
            was_enabled,
            chrono::Utc::now().timestamp_millis(),
        )?;
        job.config.enabled = true;
        job.config.updated_at = now_rfc3339();
        job.runtime.status = "running".to_string();
        job.runtime.last_error = None;
        job.runtime.recovery_note = None;
        set_runtime_checkpoint(
            &mut job.runtime,
            "start_requested",
            "사용자 요청으로 워치 작업을 시작합니다.",
        );
        push_event(
            &mut job.events,
            new_event(
                "system",
                "info",
                None,
                None,
                format!("watch job 시작: {}", job.config.name),
                job.config.dry_run,
                None,
            ),
        );
    }
    touch_workspace_job(workspace, job_id)?;
    workspace.updated_at = now_rfc3339();
    Ok(workspace.jobs[job_index].clone())
}

pub(super) fn apply_job_execution_selection(
    workspace: &mut WatchBotWorkspaceFile,
    job_id: &str,
    execution_provider: &str,
    execution_profile: &str,
    execution_account: &str,
    currency: &str,
) -> Result<bool, String> {
    let workspace_profile = workspace_execution_profile(&workspace.workspace_kind);
    let changed = {
        let Some(job) = workspace
            .jobs
            .iter_mut()
            .find(|job| job.config.id == job_id)
        else {
            return Err(format!("job not found: {job_id}"));
        };
        let normalized_provider = normalize_execution_provider(execution_provider);
        let normalized_profile = if execution_profile.trim().is_empty() {
            workspace_profile
        } else {
            normalize_execution_profile(execution_profile)
        };
        super::ownership::validate_execution_scope_change(
            job,
            &normalized_provider,
            &normalized_profile,
            execution_account,
            currency,
        )?;
        let mut changed = false;
        if job.config.execution_provider != normalized_provider {
            job.config.execution_provider = normalized_provider;
            changed = true;
        }
        if job.config.execution_profile != normalized_profile {
            job.config.execution_profile = normalized_profile;
            changed = true;
        }
        if changed {
            job.config.updated_at = now_rfc3339();
            push_event(
                &mut job.events,
                new_event(
                    "system",
                    "info",
                    None,
                    None,
                    format!(
                        "실행 계좌를 {} / {}로 반영했습니다.",
                        job.config.execution_provider, job.config.execution_profile
                    ),
                    job.config.dry_run,
                    None,
                ),
            );
        }
        changed
    };
    if changed {
        touch_workspace_job(workspace, job_id)?;
    }
    Ok(changed)
}

pub(super) fn stop_job_in_workspace(
    workspace: &mut WatchBotWorkspaceFile,
    job_id: &str,
) -> Result<WatchBotPersistedJob, String> {
    let job_index = workspace
        .jobs
        .iter()
        .position(|job| job.config.id == job_id)
        .ok_or_else(|| format!("job not found: {job_id}"))?;
    {
        let job = &mut workspace.jobs[job_index];
        job.config.enabled = false;
        job.runtime.status = "stopped".to_string();
        job.runtime.next_run_at = None;
        job.config.updated_at = now_rfc3339();
        set_runtime_checkpoint(
            &mut job.runtime,
            "stop_requested",
            "사용자 요청으로 워치 작업을 중지합니다.",
        );
        push_event(
            &mut job.events,
            new_event(
                "system",
                "info",
                None,
                None,
                format!("watch job 중지: {}", job.config.name),
                job.config.dry_run,
                None,
            ),
        );
    }
    touch_workspace_job(workspace, job_id)?;
    workspace.updated_at = now_rfc3339();
    Ok(workspace.jobs[job_index].clone())
}

pub(super) fn prepare_job_run_now(workspace: &mut WatchBotWorkspaceFile, job_id: &str) -> bool {
    let mut cleared_block_state = false;
    if let Some(job) = workspace
        .jobs
        .iter_mut()
        .find(|job| job.config.id == job_id)
    {
        if clear_retryable_block_state(job) {
            push_event(
                &mut job.events,
                new_event(
                    "system",
                    "info",
                    None,
                    None,
                    "사용자 즉시 실행 요청으로 blocked 상태를 다시 평가합니다.".to_string(),
                    job.config.dry_run,
                    None,
                ),
            );
            cleared_block_state = true;
        }
    }
    if cleared_block_state {
        let _ = touch_workspace_job(workspace, job_id);
        workspace.updated_at = now_rfc3339();
    }
    cleared_block_state
}

pub(super) fn apply_kill_switch(
    workspace: &mut WatchBotWorkspaceFile,
    enabled: bool,
) -> WatchBotWorkspaceFile {
    workspace.kill_switch = enabled;
    workspace.updated_at = now_rfc3339();
    for job in &mut workspace.jobs {
        job.runtime.status = if enabled && job.config.enabled {
            "paused".to_string()
        } else if job.config.enabled {
            "running".to_string()
        } else {
            "stopped".to_string()
        };
        set_runtime_checkpoint(
            &mut job.runtime,
            if enabled {
                "kill_switch_enabled"
            } else {
                "kill_switch_released"
            },
            if enabled {
                "글로벌 킬 스위치로 주문 실행이 차단되었습니다."
            } else {
                "글로벌 킬 스위치를 해제하고 런타임을 재개합니다."
            },
        );
        push_event(
            &mut job.events,
            new_event(
                "system",
                if enabled { "warning" } else { "info" },
                None,
                None,
                if enabled {
                    "global kill switch enabled".to_string()
                } else {
                    "global kill switch released".to_string()
                },
                job.config.dry_run,
                None,
            ),
        );
    }
    touch_all_workspace_jobs(workspace);
    workspace.clone()
}

pub(super) fn apply_workspace_settings_request(
    workspace: &mut WatchBotWorkspaceFile,
    request: &WorkspaceSettingsRequest,
) {
    let previous_paper_starting_cash = workspace.settings.paper_starting_cash.max(1);
    let mut paper_starting_cash_changed = None;
    if let Some(paper_starting_cash) = request.paper_starting_cash.filter(|value| *value > 0) {
        let normalized_cash = paper_starting_cash.max(1);
        workspace.settings.paper_starting_cash = normalized_cash;
        if normalized_cash != previous_paper_starting_cash {
            paper_starting_cash_changed = Some((previous_paper_starting_cash, normalized_cash));
        }
    }
    if let Some(commission_rate_pct) = request.commission_rate_pct {
        workspace.settings.commission_rate_pct = commission_rate_pct.max(0.0);
    }
    if let Some(tax_rate_pct) = request.tax_rate_pct {
        workspace.settings.tax_rate_pct = tax_rate_pct.max(0.0);
    }
    if let Some(slippage_rate_pct) = request.slippage_rate_pct {
        workspace.settings.slippage_rate_pct = slippage_rate_pct.max(0.0);
    }
    if workspace.workspace_kind == WATCH_BOT_WORKSPACE_KIND_DRY_RUN {
        let settings_snapshot = workspace.settings.clone();
        for job in &mut workspace.jobs {
            let money = resolve_job_money(&job.config.stocks).unwrap_or(WatchBotMoney::KRW);
            let execution_settings =
                resolved_job_execution_settings(&job.config, &settings_snapshot);
            if let Some((old_cash, new_cash)) = paper_starting_cash_changed {
                if rebase_dry_run_job_for_starting_cash(job, execution_settings, old_cash, new_cash)
                {
                    job.runtime.recovery_note = Some(format!(
                        "가상 시작 자금을 {}에서 {}으로 다시 기준화했습니다.",
                        money.format_ledger(money.config_amount_to_ledger(old_cash)),
                        money.format_ledger(money.config_amount_to_ledger(new_cash))
                    ));
                    push_event(
                        &mut job.events,
                        new_event(
                            "system",
                            "info",
                            None,
                            None,
                            format!(
                                "가상 시작 자금을 {}에서 {}으로 반영하고 dry-run 원장을 즉시 재계산했습니다.",
                                money.format_ledger(money.config_amount_to_ledger(old_cash)),
                                money.format_ledger(money.config_amount_to_ledger(new_cash))
                            ),
                            true,
                            None,
                        ),
                    );
                }
            } else if job.config.dry_run {
                refresh_dry_run_job_snapshots(job, execution_settings);
            }
        }
    }
    for job in &mut workspace.jobs {
        if clear_retryable_block_state(job) {
            job.runtime.recovery_note = Some(
                "공통 설정 변경으로 cash/limit block 상태를 초기화하고 재평가 대기 상태로 되돌렸습니다."
                    .to_string(),
            );
            push_event(
                &mut job.events,
                new_event(
                    "system",
                    "info",
                    None,
                    None,
                    "공통 설정 변경으로 blocked 상태를 초기화했습니다.".to_string(),
                    job.config.dry_run,
                    None,
                ),
            );
        }
    }
    touch_all_workspace_jobs(workspace);
    workspace.settings.updated_at = Some(now_rfc3339());
    workspace.updated_at = now_rfc3339();
}
