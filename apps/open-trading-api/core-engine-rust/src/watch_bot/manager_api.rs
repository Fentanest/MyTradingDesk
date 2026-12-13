//! N9-13 detail overlays the latest completed memory sample on the read clone.
//! Mutating workspace state during reads was rejected because it breaks durable CAS.
//! W-R04-c: emergency stop waits for detached publication before disabling the
//! workspace. Never wait for its commit guard while holding the manager mutex;
//! transient commit contention must not become a permanent unavailable gate.
use std::collections::BTreeMap;
use std::sync::Arc;

use crate::state::EngineState;

use super::api::{normalize_execution_profile, normalize_execution_provider};
use super::*;

// Serialize refresh with the task's final release, including panic/cancellation
// after the loop has removed its handle. Job IDs are only workspace-unique.
static CACHE_PROTECTION_RUNS: std::sync::LazyLock<std::sync::Mutex<std::collections::HashSet<tokio::task::Id>>> =
    std::sync::LazyLock::new(Default::default);

fn cache_protection_id(job_id: &str, task_id: tokio::task::Id) -> String {
    format!("{}:{task_id}", crate::calendar_contract::hash(job_id.as_bytes()))
}

struct JobCacheProtection {
    root: String,
    owner: String,
    task_id: tokio::task::Id,
}

impl Drop for JobCacheProtection {
    fn drop(&mut self) {
        let mut runs = CACHE_PROTECTION_RUNS.lock().unwrap_or_else(|e| e.into_inner());
        runs.remove(&self.task_id);
        super::history::release_job_protection(&self.root, &self.owner);
    }
}

fn screenshot_reference_allowed(reference: &str) -> bool {
    let lower = reference.to_ascii_lowercase();
    if lower.starts_with("https://") || lower.starts_with("http://") {
        return true;
    }
    if reference.starts_with(['/', '\\', '~']) || reference.contains(':') {
        return false;
    }
    !reference
        .split(['/', '\\'])
        .any(|component| component == "." || component == "..")
}

// The server owns one account selection per provider/profile. The manager's
// lock covers every workspace, so a second user/mode cannot bypass admission.
fn fingerprint_peers(guard: &WatchBotState, key: &super::workspace::WorkspaceKey, job_id: &str, dry_run: bool) -> Vec<WatchBotPersistedJob> {
    guard.workspaces.iter().filter(|(other_key, workspace)|
        (*other_key == key || !dry_run)
        && workspace_unavailable_reason(guard, other_key, &workspace.workspace_kind).is_none())
        .flat_map(|(other_key, workspace)| workspace.jobs.iter().filter(move |job|
            !(other_key == key && job.config.id == job_id)
            && (other_key == key || !job.config.dry_run)))
        .cloned().collect()
}

pub(super) fn revalidate_live_fingerprints(state: &EngineState, guard: &mut WatchBotState) {
    // Recheck live accounts across workspace identities as one ordered
    // set. Local recovery above still handles isolated dry-run accounts.
    let mut scopes = guard.workspaces.iter().filter(|(key, workspace)|
        workspace_unavailable_reason(guard, key, &workspace.workspace_kind).is_none())
        .flat_map(|(key, workspace)| workspace.jobs.iter().filter(|j| !j.config.dry_run)
            .map(move |j| (key.clone(), j.clone())))
        .collect::<Vec<_>>();
    scopes.sort_by(|a, b| (&a.0.user_id, &a.0.mode, &a.0.workspace_kind).cmp(&(&b.0.user_id, &b.0.mode, &b.0.workspace_kind)));
    let mut jobs = scopes.iter().map(|(_, job)| job.clone()).collect::<Vec<_>>();
    super::fingerprint::revalidate_restart(state, &mut jobs);
    let mut before = HashMap::new();
    for ((key, old), updated) in scopes.into_iter().zip(jobs) {
        if old.config.enabled == updated.config.enabled
            && serde_json::to_value(&old.runtime).ok() == serde_json::to_value(&updated.runtime).ok() { continue; }
        let workspace = guard.workspaces.get_mut(&key).unwrap();
        before.entry(key).or_insert_with(|| workspace.clone());
        upsert_workspace_job(workspace, updated);
    }
    for (key, snapshot) in before {
        let workspace = guard.workspaces.get_mut(&key).unwrap();
        workspace.updated_at = now_rfc3339();
        if let Err(error) = save_workspace_file_or_restore(&state.data_root, workspace, snapshot) {
            guard.unavailable_workspaces.insert(key, format!("account fingerprint recovery save failed: {error}"));
        }
    }
}

impl WatchBotManager {
    pub async fn bootstrap(&self, state: Arc<EngineState>) {
        let loaded = load_all_workspaces(&state.data_root);
        let mut jobs_to_start: Vec<(String, String, String, String)> = Vec::new();
        {
            let mut guard = self.inner.lock().await;
            guard.unavailable_workspaces = loaded.unavailable_workspaces;
            guard.unavailable_workspace_kinds = loaded.unavailable_workspace_kinds;
            'workspace: for mut workspace in loaded.workspaces {
                let key = workspace_key(
                    &workspace.user_id,
                    &workspace.mode,
                    &workspace.workspace_kind,
                );
                if guard.workspaces.contains_key(&key) {
                    continue;
                }
                if workspace_unavailable_reason(&guard, &key, &workspace.workspace_kind).is_some() {
                    // Exact identity/alias ambiguity or an unenumerable subtree
                    // can coexist with one known-good file. Keep that state
                    // inspectable for emergency stop, but never mutate, save,
                    // or start it until a clean bootstrap proves uniqueness.
                    guard.workspaces.insert(key, workspace);
                    continue;
                }
                let durable_snapshot = workspace.clone();
                let mut workspace_jobs_to_start = Vec::new();
                let mut workspace_dirty = migrate_legacy_job_execution_settings(&mut workspace);
                let mut stop_intents_to_clear = Vec::new();
                for job in &mut workspace.jobs {
                    let stop_key = runtime_key(
                        &workspace.user_id,
                        &workspace.mode,
                        &workspace.workspace_kind,
                        &job.config.id,
                    );
                    match has_emergency_stop_intent(&state.data_root, &stop_key) {
                        Ok(false) => {}
                        Ok(true) => {
                            stop_intents_to_clear.push(stop_key);
                            if job.config.enabled {
                                job.config.enabled = false;
                                job.runtime.status = "stopped".to_string();
                                job.runtime.last_error = Some(
                                    "재시작 전 긴급 중지 기록이 있어 작업을 멈췄습니다."
                                        .to_string(),
                                );
                                job.runtime.recovery_note = Some(
                                    "중지 상태를 저장한 뒤 긴급 중지 기록을 지웁니다."
                                        .to_string(),
                                );
                                workspace_dirty = true;
                            }
                        }
                        Err(error) => {
                            guard.unavailable_workspaces.insert(
                                key.clone(),
                                format!(
                                    "emergency stop-intent를 판독할 수 없어 자동 기동을 차단했습니다: {error}"
                                ),
                            );
                            guard.workspaces.insert(key, workspace);
                            continue 'workspace;
                        }
                    }
                }
                for job in &mut workspace.jobs {
                    // 전략 스냅샷: 작업별 실행 검증보다 먼저 처리한다. 있으면 해시 무결성 검증으로 보존,
                    // 레거시(없음)는 디스크에서 1회 백필한다. 실패하면 fail-closed 로 정지한다.
                    if job.config.enabled
                        && job.config.builder_state.is_none()
                        && !job.config.strategy_id.trim().is_empty()
                    {
                        let had_snapshot = job.config.strategy_snapshot_yaml.is_some()
                            || job.config.strategy_snapshot_sha256.is_some();
                        let outcome = super::decision::preserve_or_capture_strategy_snapshot(
                            &state,
                            &mut job.config,
                        )
                        .and_then(|_| {
                            if had_snapshot {
                                Ok(())
                            } else {
                                super::observation::refresh_requirements(job).map(|_| ())
                            }
                        });
                        if let Err(error) = outcome {
                            job.config.enabled = false;
                            job.runtime.status = "error".to_string();
                            job.runtime.last_error = Some(error);
                            job.runtime.recovery_note = Some(
                                "전략 파일을 확인한 뒤 다시 시작해 주세요.".to_string(),
                            );
                            workspace_dirty = true;
                            continue;
                        }
                        if !had_snapshot {
                            workspace_dirty = true;
                        }
                    }
                    if !job.config.dry_run {
                        match resolve_job_money(&job.config.stocks) {
                            Ok(money) => {
                                if super::ownership::ensure_job_ownership(
                                    job,
                                    &state.data_root,
                                    money,
                                ) {
                                    workspace_dirty = true;
                                }
                            }
                            Err(error) => {
                                job.config.enabled = false;
                                job.runtime.status = "error".to_string();
                                job.runtime.last_error = Some(error);
                                job.runtime.recovery_note = Some(
                                    "작업 종목의 시장을 고친 뒤 다시 시작해 주세요."
                                        .to_string(),
                                );
                                workspace_dirty = true;
                                continue;
                            }
                        }
                    }
                    if job.config.enabled
                        && job.config.execution_provider == "ls"
                        && resolve_job_money(&job.config.stocks).is_ok_and(|money| !money.is_us())
                    {
                        if let Err(error) = super::gateway::validate_ls_venue_policy(
                            job.config.market_session.as_deref(),
                            &job.config.execution_policy,
                        ) {
                            job.config.enabled = false;
                            job.runtime.status = "error".into();
                            job.runtime.last_error = Some(error);
                            job.runtime.recovery_note =
                                Some("LS 거래소 정책을 선택한 뒤 다시 시작해 주세요".into());
                            workspace_dirty = true;
                            continue;
                        }
                    }
                    if job.config.enabled {
                        if let Err(error) =
                            super::decision::validate_moving_average_periods(&state, &job.config)
                        {
                            job.config.enabled = false;
                            job.runtime.status = "error".to_string();
                            job.runtime.last_error = Some(error);
                            workspace_dirty = true;
                            continue;
                        }
                        if let Err(error) =
                            super::decision::validate_session_activation(&state, &job.config)
                        {
                            job.config.enabled = false;
                            job.runtime.status = "error".to_string();
                            job.runtime.last_error = Some(error);
                            job.runtime.recovery_note = Some(
                                "시장 세션과 세션 트리거 경계를 명시적으로 고친 뒤 다시 시작해야 합니다."
                                    .to_string(),
                            );
                            workspace_dirty = true;
                            continue;
                        }
                        if let Err(error) = super::decision::validate_dry_run_live_only_activation(
                            &state,
                            &job.config,
                        ) {
                            job.config.enabled = false;
                            job.runtime.status = "error".to_string();
                            job.runtime.last_error = Some(error);
                            job.runtime.recovery_note = Some(
                                "실전 전용 평가 시점을 제거하거나 라이브 잡으로 저장한 뒤 시작해야 합니다."
                                    .to_string(),
                            );
                            workspace_dirty = true;
                            continue;
                        }
                        if normalize_execution_provider(&job.config.execution_provider).is_empty() {
                            job.config.enabled = false;
                            job.runtime.status = "error".to_string();
                            job.runtime.last_error = Some(
                                "주문 증권사가 지정되지 않아 자동 복구하지 않았습니다".to_string(),
                            );
                            job.runtime.recovery_note = Some(
                                "실행 브로커를 명시 선택한 뒤 다시 시작해야 합니다.".to_string(),
                            );
                            workspace_dirty = true;
                            continue;
                        }
                        match benchmark_capability_snapshot(&state, &job.config) {
                            Ok(resolutions) => {
                                job.config.benchmark_resolutions = resolutions;
                            }
                            Err(error) => {
                                job.runtime.status = "error".to_string();
                                job.runtime.last_error = Some(error);
                                job.runtime.recovery_note = Some(
                                    "비교 지수 조건 미충족 · 재시작 필요"
                                        .to_string(),
                                );
                                workspace_dirty = true;
                                continue;
                            }
                        }
                        job.runtime.status = "recovering".to_string();
                        job.runtime.recovery_note =
                            Some("이전 프로세스 종료 이후 작업을 복구하는 중입니다.".to_string());
                        set_runtime_checkpoint(
                            &mut job.runtime,
                            "bootstrap_recovery",
                            "이전 실행 상태를 로드하고 워치 루프를 재시작합니다.",
                        );
                        workspace_jobs_to_start.push((
                            workspace.user_id.clone(),
                            workspace.mode.clone(),
                            workspace.workspace_kind.clone(),
                            job.config.id.clone(),
                        ));
                        workspace_dirty = true;
                    }
                }
                if workspace.workspace_kind == WATCH_BOT_WORKSPACE_KIND_DRY_RUN {
                    workspace_dirty |= super::fingerprint::revalidate_restart(&state, &mut workspace.jobs);
                }
                workspace_jobs_to_start.retain(|(_, _, _, id)| workspace.jobs.iter().any(|j| j.config.id == *id && j.config.enabled));
                if workspace_dirty {
                    touch_all_workspace_jobs(&mut workspace);
                    workspace.updated_at = now_rfc3339();
                    if let Err(error) =
                        save_workspace_file_with_head(&state.data_root, &mut workspace)
                    {
                        guard.unavailable_workspaces.insert(
                            key.clone(),
                            format!(
                                "bootstrap recovery/migration 저장에 실패해 자동 기동을 차단했습니다: {error}"
                            ),
                        );
                        guard.workspaces.insert(key, durable_snapshot);
                        continue;
                    }
                }
                for stop_key in stop_intents_to_clear {
                    if let Err(error) = clear_emergency_stop_intent(&state.data_root, &stop_key) {
                        workspace_jobs_to_start.clear();
                        guard.unavailable_workspaces.insert(
                            key.clone(),
                            format!(
                                "durable 비활성 저장 뒤 emergency stop-intent 회수에 실패했습니다: {error}"
                            ),
                        );
                        break;
                    }
                }
                jobs_to_start.extend(workspace_jobs_to_start);
                guard.workspaces.insert(key, workspace);
            }
            revalidate_live_fingerprints(&state, &mut guard);
            jobs_to_start.retain(|(user, mode, kind, id)| {
                let key = workspace_key(user, mode, kind);
                workspace_unavailable_reason(&guard, &key, kind).is_none()
                    && guard.workspaces.get(&key).is_some_and(|w| w.jobs.iter().any(|j| j.config.id == *id && j.config.enabled))
            });
        }
        for (user_id, mode, workspace_kind, job_id) in jobs_to_start {
            let _ = self
                .spawn_job_loop(state.clone(), &user_id, &mode, &workspace_kind, &job_id)
                .await;
        }
    }

    pub async fn dashboard(
        &self,
        state: &EngineState,
        user_id: &str,
        mode: &str,
        workspace_kind: &str,
    ) -> Result<WatchBotDashboardResponse, String> {
        let workspace = self
            .workspace_snapshot_checked(user_id, mode, workspace_kind)
            .await?;
        let mut response = build_dashboard_response(
            user_id,
            mode,
            workspace_kind,
            &workspace,
        );
        // SPL-S8-UI: attach the server-resolved effective policy per job.
        for summary in &mut response.jobs {
            if let Some(job) = workspace.jobs.iter().find(|job| job.config.id == summary.id) {
                summary.effective_policy = Some(effective_policy_view(state, &job.config));
            }
        }
        Ok(response)
    }

    pub async fn list_jobs(
        &self,
        state: &EngineState,
        user_id: &str,
        mode: &str,
        workspace_kind: &str,
    ) -> Result<Vec<WatchBotJobSummary>, String> {
        Ok(self
            .workspace_snapshot_checked(user_id, mode, workspace_kind)
            .await?
            .jobs
            .iter()
            .map(|job| WatchBotJobSummary {
                effective_policy: Some(effective_policy_view(state, &job.config)),
                ..job_summary(job)
            })
            .collect())
    }

    pub async fn get_job(
        &self,
        user_id: &str,
        mode: &str,
        workspace_kind: &str,
        job_id: &str,
    ) -> Option<WatchBotPersistedJob> {
        self.workspace_snapshot(user_id, mode, workspace_kind)
            .await
            .jobs
            .into_iter()
            .find(|job| job.config.id == job_id)
    }

    pub async fn get_job_checked(
        &self,
        user_id: &str,
        mode: &str,
        workspace_kind: &str,
        job_id: &str,
    ) -> Result<Option<WatchBotPersistedJob>, String> {
        Ok(self
            .workspace_snapshot_checked(user_id, mode, workspace_kind)
            .await?
            .jobs
            .into_iter()
            .find(|job| job.config.id == job_id)
            .map(|mut job| {
                if let Some(metrics) =
                    self.last_cycle_metrics(&runtime_key(user_id, mode, workspace_kind, job_id))
                {
                    job.runtime.last_cycle_metrics = Some(metrics);
                }
                if let Ok(money) = resolve_job_money(&job.config.stocks) {
                    job.runtime.daily_buy_date = super::portfolio_risk::market_date_key(Utc::now().timestamp(), money);
                }
                job
            }))
    }

    pub(super) async fn refresh_workspace_ownership_diagnostics(
        &self,
        state: &EngineState,
        user_id: &str,
        mode: &str,
        workspace_kind: &str,
    ) -> Result<(), String> {
        if normalize_workspace_kind(workspace_kind) == WATCH_BOT_WORKSPACE_KIND_DRY_RUN {
            return Ok(());
        }
        let snapshot = self.workspace_snapshot(user_id, mode, workspace_kind).await;
        let execution_scopes = snapshot
            .jobs
            .iter()
            .filter(|job| !job.config.dry_run)
            .map(|job| super::ownership::OwnershipExecutionScope {
                job_id: job.config.id.clone(),
                provider: job.config.execution_provider.clone(),
                profile: job.config.execution_profile.clone(),
                account: super::fill_runtime::live_execution_account_scope(
                    state,
                    &job.config.execution_provider,
                ),
                currency: super::ownership::job_currency(job),
            })
            .collect::<Vec<_>>();
        let targets = super::ownership::workspace_ownership_observation_targets(&snapshot);
        if targets.is_empty() && execution_scopes.is_empty() {
            return Ok(());
        }
        let mut observations = Vec::with_capacity(targets.len());
        for (index, target) in targets.into_iter().enumerate() {
            let observed_at = now_rfc3339();
            let observation_id = format!(
                "poll:{}:{}:{}:{}:{}:{}",
                observed_at,
                index,
                target.scope.provider,
                target.scope.profile,
                target.scope.account,
                target.scope.currency
            );
            let resolved_account =
                super::fill_runtime::live_execution_account_scope(state, &target.scope.provider);
            let result = if !super::ownership::scope_is_accessible(&target.scope, &resolved_account)
            {
                super::ownership::OwnershipObservationResult::ScopeUnavailable(
                    "저장된 소유 계좌에 현재 인증 정보로 접근할 수 없어 보유 수량을 확인하지 못했습니다."
                        .to_string(),
                )
            } else {
                let holdings = super::gateway::fetch_gateway_market_holdings(
                    &super::gateway::GatewayMarketContext {
                        client: &state.http,
                        gateway_base: &state.gateway_internal_url,
                        user_id,
                        mode,
                        execution_provider: &target.scope.provider,
                        execution_profile: &target.scope.profile,
                        money: if target.scope.currency == "USD" { WatchBotMoney::USD } else { WatchBotMoney::KRW },
                        stocks: &target.stocks,
                    },
                )
                .await;
                match holdings {
                    Ok(rows) => super::ownership::OwnershipObservationResult::Success(
                        rows.into_iter()
                            .fold(BTreeMap::new(), |mut quantities, row| {
                                quantities.insert(
                                    row.stock_code.trim().to_ascii_uppercase(),
                                    row.quantity,
                                );
                                quantities
                            }),
                    ),
                    Err(_) => super::ownership::OwnershipObservationResult::FetchFailed,
                }
            };
            observations.push(super::ownership::OwnershipBrokerObservation {
                scope: target.scope,
                observation_id,
                observed_at,
                kind: "polling".to_string(),
                result,
            });
        }

        let key = workspace_key(user_id, mode, workspace_kind);
        let mut guard = self.inner.lock().await;
        let workspace = available_workspace_mut(&mut guard, &key, user_id, mode, workspace_kind)?;
        let durable_snapshot = workspace.clone();
        let mut semantic_jobs = super::ownership::apply_workspace_execution_scope_diagnostics(
            workspace,
            &execution_scopes,
        );
        let mismatch_changes =
            super::ownership::apply_workspace_ownership_observations(workspace, &observations);
        semantic_jobs.extend(mismatch_changes.semantic_job_ids);
        if !semantic_jobs.is_empty() || mismatch_changes.telemetry_changed {
            for job_id in semantic_jobs {
                touch_workspace_job(workspace, &job_id)?;
            }
            workspace.updated_at = now_rfc3339();
            save_workspace_file_or_restore(&state.data_root, workspace, durable_snapshot)?;
        }
        Ok(())
    }

    pub async fn get_settings(
        &self,
        user_id: &str,
        mode: &str,
        workspace_kind: &str,
    ) -> Result<WatchBotWorkspaceSettingsResponse, String> {
        let workspace = self
            .workspace_snapshot_checked(user_id, mode, workspace_kind)
            .await?;
        Ok(build_settings_response(
            user_id,
            mode,
            workspace_kind,
            workspace.settings,
        ))
    }

    pub async fn research_outcomes(&self, run_id: &str) -> Vec<WatchBotResearchOutcome> {
        let run_id = run_id.trim();
        if run_id.is_empty() {
            return Vec::new();
        }
        let guard = self.inner.lock().await;
        let mut rows = guard
            .workspaces
            .values()
            .flat_map(|workspace| &workspace.jobs)
            .flat_map(|job| &job.research_outcomes)
            .filter(|row| row.research_run_id == run_id)
            .cloned()
            .collect::<Vec<_>>();
        rows.sort_by(|left, right| {
            left.closed_at
                .cmp(&right.closed_at)
                .then_with(|| left.id.cmp(&right.id))
        });
        rows
    }

    pub async fn get_stock_detail(
        &self,
        user_id: &str,
        mode: &str,
        workspace_kind: &str,
        job_id: &str,
        stock_code: &str,
    ) -> Result<Option<WatchBotStockDetailResponse>, String> {
        let workspace = self
            .workspace_snapshot_checked(user_id, mode, workspace_kind)
            .await?;
        let job = workspace
            .jobs
            .into_iter()
            .find(|job| job.config.id == job_id);
        Ok(job.and_then(|job| {
            build_stock_detail_response(user_id, mode, workspace_kind, job, stock_code)
        }))
    }

    /// Read-only chart overlay lines of one stock (frozen strategy snapshot + cached bars).
    #[allow(clippy::too_many_arguments)]
    pub async fn get_indicator_series(
        &self,
        state: Arc<EngineState>,
        user_id: &str,
        mode: &str,
        workspace_kind: &str,
        job_id: &str,
        stock_code: &str,
        timeframe: Option<String>,
        limit: Option<usize>,
    ) -> Result<Option<super::indicator_series::IndicatorSeriesResponse>, String> {
        let workspace = self
            .workspace_snapshot_checked(user_id, mode, workspace_kind)
            .await?;
        let Some(job) = workspace.jobs.into_iter().find(|job| job.config.id == job_id) else {
            return Ok(None);
        };
        if !job.stocks.iter().any(|stock| stock.code.eq_ignore_ascii_case(stock_code)) {
            return Ok(None);
        }
        let stock_code = stock_code.to_string();
        tokio::task::spawn_blocking(move || {
            super::indicator_series::build_response(
                &state,
                &job,
                &stock_code,
                timeframe.as_deref(),
                limit,
                chrono::Utc::now(),
            )
        })
        .await
        .map(Some)
        .map_err(|error| error.to_string())
    }

    pub async fn decide_approval_candidate(
        &self,
        state: Arc<EngineState>,
        user_id: &str,
        mode: &str,
        workspace_kind: &str,
        job_id: &str,
        candidate_id: &str,
        decision: &str,
        quantity: Option<u64>,
        note: Option<String>,
    ) -> Result<WatchBotApprovalCandidate, String> {
        let key = workspace_key(user_id, mode, workspace_kind);
        let mut guard = self.inner.lock().await;
        let workspace = available_workspace_mut(&mut guard, &key, user_id, mode, workspace_kind)?;
        let durable_snapshot = workspace.clone();
        let job = workspace
            .jobs
            .iter_mut()
            .find(|job| job.config.id == job_id)
            .ok_or_else(|| "작업을 찾을 수 없습니다".to_string())?;
        let decided = super::approval::decide_candidate(
            &mut job.approval_candidates,
            candidate_id,
            decision,
            quantity,
            note,
        )?;
        touch_workspace_job(workspace, job_id)?;
        workspace.updated_at = now_rfc3339();
        save_workspace_file_or_restore(&state.data_root, workspace, durable_snapshot)?;
        Ok(decided)
    }

    pub async fn admit_legacy_approval_policy(
        &self,
        state: Arc<EngineState>,
        user_id: &str,
        mode: &str,
        workspace_kind: &str,
        job_id: &str,
        approval_mode: &str,
    ) -> Result<WatchBotJobSummary, String> {
        let key = workspace_key(user_id, mode, workspace_kind);
        let mut guard = self.inner.lock().await;
        let workspace = available_workspace_mut(&mut guard, &key, user_id, mode, workspace_kind)?;
        let durable_snapshot = workspace.clone();
        let job = workspace
            .jobs
            .iter_mut()
            .find(|job| job.config.id == job_id)
            .ok_or_else(|| "작업을 찾을 수 없습니다".to_string())?;
        super::approval::admit_legacy_policy(job, approval_mode)?;
        push_event(
            &mut job.events,
            new_event(
                "approval_policy",
                "warning",
                None,
                None,
                format!(
                    "기존 실전 작업 승인 방식 확정: {}",
                    if job.config.approval_mode == "automatic" { "자동 승인" } else { "수동 승인" }
                ),
                false,
                None,
            ),
        );
        let summary = job_summary(job);
        touch_workspace_job(workspace, job_id)?;
        workspace.updated_at = now_rfc3339();
        save_workspace_file_or_restore(&state.data_root, workspace, durable_snapshot)?;
        Ok(summary)
    }

    pub async fn admit_legacy_ownership(
        &self,
        state: Arc<EngineState>,
        user_id: &str,
        mode: &str,
        workspace_kind: &str,
        job_id: &str,
        stock_code: &str,
        decision: &str,
        quantity: Option<u64>,
        avg_entry_price: Option<f64>,
        confirm_scope: bool,
        requested_provider: Option<&str>,
        requested_profile: Option<&str>,
    ) -> Result<WatchBotOwnershipLedger, String> {
        let key = workspace_key(user_id, mode, workspace_kind);
        let mut guard = self.inner.lock().await;
        let workspace = available_workspace_mut(&mut guard, &key, user_id, mode, workspace_kind)?;
        let durable_snapshot = workspace.clone();
        let job = workspace
            .jobs
            .iter_mut()
            .find(|job| job.config.id == job_id)
            .ok_or_else(|| "작업을 찾을 수 없습니다".to_string())?;
        let money = resolve_job_money(&job.config.stocks)?;
        let not_owned = matches!(
            decision.trim().to_ascii_lowercase().as_str(),
            "not_owned" | "not-owned"
        );
        let configured_provider = normalize_execution_provider(&job.config.execution_provider);
        let requested_provider = requested_provider.map(normalize_execution_provider);
        if requested_provider.as_ref().is_some_and(String::is_empty) {
            return Err(
                "주문 증권사를 선택해야 합니다".to_string(),
            );
        }
        if !configured_provider.is_empty()
            && requested_provider
                .as_deref()
                .is_some_and(|requested| requested != configured_provider)
        {
            return Err(
                "증권사 불일치"
                    .to_string(),
            );
        }
        let provider = if configured_provider.is_empty() {
            requested_provider.unwrap_or_default()
        } else {
            configured_provider
        };
        if provider.is_empty() && !not_owned {
            return Err(
                "작업 소유를 확인하려면 주문 증권사를 선택해야 합니다.".to_string(),
            );
        }
        let profile = normalize_execution_profile(&job.config.execution_profile);
        if let Some(requested) = requested_profile {
            if !matches!(
                requested.trim().to_ascii_lowercase().as_str(),
                "prod" | "paper" | "vps"
            ) || normalize_execution_profile(requested) != profile
            {
                return Err(
                    "계좌 구분 불일치"
                        .to_string(),
                );
            }
        }
        let account = super::fill_runtime::live_execution_account_scope(&state, &provider);
        let changed = super::ownership::admit_ownership_symbol(
            job,
            &state.data_root,
            money,
            stock_code,
            decision,
            quantity,
            avg_entry_price,
            &provider,
            &profile,
            &account,
            confirm_scope,
        )?;
        if changed {
            push_event(
                &mut job.events,
                new_event(
                    "ownership",
                    "warning",
                    Some(stock_code),
                    None,
                    format!(
                        "작업 소유권 확정: {} · 남은 확인 {}개",
                        match decision.trim().to_ascii_lowercase().as_str() {
                            "not_owned" | "not-owned" => "작업 소유 아님",
                            "reassign_owned" | "reassign-owned" => "소유 작업 변경",
                            _ => "작업 소유",
                        },
                        job.ownership.ambiguous_symbols.len()
                    ),
                    false,
                    None,
                ),
            );
        }
        let result = job.ownership.clone();
        if changed {
            touch_workspace_job(workspace, job_id)?;
            workspace.updated_at = now_rfc3339();
            save_workspace_file_or_restore(&state.data_root, workspace, durable_snapshot)?;
        }
        Ok(result)
    }

    pub async fn upsert_journal_entry(
        &self,
        state: Arc<EngineState>,
        user_id: &str,
        mode: &str,
        workspace_kind: &str,
        job_id: &str,
        request: JournalUpsertRequest,
    ) -> Result<WatchBotJournalEntry, String> {
        fn bounded(value: String, label: &str, maximum: usize) -> Result<String, String> {
            let value = value.trim().to_string();
            if value.len() > maximum {
                return Err(format!("{label}: 최대 {maximum}바이트까지 입력할 수 있습니다"));
            }
            Ok(value)
        }
        fn bounded_list(
            values: Vec<String>,
            label: &str,
            maximum_items: usize,
            maximum_bytes: usize,
        ) -> Result<Vec<String>, String> {
            if values.len() > maximum_items {
                return Err(format!("{label}: 최대 {maximum_items}개까지 입력할 수 있습니다"));
            }
            values
                .into_iter()
                .map(|value| bounded(value, label, maximum_bytes))
                .filter(|value| value.as_ref().map(|text| !text.is_empty()).unwrap_or(true))
                .collect()
        }

        let stock_code = bounded(request.stock_code, "종목 코드", 32)?;
        if stock_code.is_empty() {
            return Err("종목 코드를 입력해야 합니다".to_string());
        }
        let thesis = bounded(request.thesis, "투자 논지", 10_000)?;
        let postmortem = bounded(request.postmortem, "사후 평가", 10_000)?;
        let evidence = bounded_list(request.evidence, "근거", 32, 2_048)?;
        let compared_strategy_ids = bounded_list(
            request.compared_strategy_ids,
            "비교 전략 번호",
            16,
            128,
        )?;
        let screenshot_refs = bounded_list(request.screenshot_refs, "스크린샷 주소", 16, 2_048)?;
        if screenshot_refs
            .iter()
            .any(|reference| !screenshot_reference_allowed(reference))
        {
            return Err(
                "스크린샷 주소는 웹 주소나 저장소 안 상대 경로만 쓸 수 있습니다"
                    .to_string(),
            );
        }
        if thesis.is_empty()
            && postmortem.is_empty()
            && evidence.is_empty()
            && screenshot_refs.is_empty()
        {
            return Err(
                "투자 논지·근거·스크린샷 주소·사후 평가 중 하나 이상을 입력해야 합니다"
                    .to_string(),
            );
        }

        let key = workspace_key(user_id, mode, workspace_kind);
        let mut guard = self.inner.lock().await;
        let workspace = available_workspace_mut(&mut guard, &key, user_id, mode, workspace_kind)?;
        let durable_snapshot = workspace.clone();
        let job = workspace
            .jobs
            .iter_mut()
            .find(|job| job.config.id == job_id)
            .ok_or_else(|| "작업을 찾을 수 없습니다".to_string())?;
        if !job
            .stocks
            .iter()
            .any(|stock| stock.code.eq_ignore_ascii_case(&stock_code))
        {
            return Err("종목을 찾을 수 없습니다".to_string());
        }
        let requested_strategy = request.strategy_id.trim();
        if !requested_strategy.is_empty()
            && !requested_strategy.eq_ignore_ascii_case(&job.config.strategy_id)
        {
            return Err("기록의 전략이 작업의 전략과 다릅니다".to_string());
        }
        let now = now_rfc3339();
        let requested_id = request.id.trim();
        let entry = if requested_id.is_empty() {
            WatchBotJournalEntry {
                id: format!(
                    "journal-{}-{}",
                    stock_code.to_ascii_uppercase(),
                    chrono::Utc::now().timestamp_micros()
                ),
                stock_code: stock_code.to_ascii_uppercase(),
                strategy_id: job.config.strategy_id.clone(),
                compared_strategy_ids,
                thesis,
                evidence,
                screenshot_refs,
                postmortem,
                created_at: now.clone(),
                updated_at: now.clone(),
            }
        } else {
            let existing = job
                .journal_entries
                .iter()
                .find(|entry| entry.id == requested_id)
                .ok_or_else(|| "기록을 찾을 수 없습니다".to_string())?;
            if !existing.stock_code.eq_ignore_ascii_case(&stock_code) {
                return Err("다른 종목의 기록입니다".to_string());
            }
            WatchBotJournalEntry {
                id: existing.id.clone(),
                stock_code: existing.stock_code.clone(),
                strategy_id: existing.strategy_id.clone(),
                compared_strategy_ids,
                thesis,
                evidence,
                screenshot_refs,
                postmortem,
                created_at: existing.created_at.clone(),
                updated_at: now.clone(),
            }
        };
        if let Some(existing) = job
            .journal_entries
            .iter_mut()
            .find(|existing| existing.id == entry.id)
        {
            *existing = entry.clone();
        } else {
            job.journal_entries.push(entry.clone());
        }
        touch_workspace_job(workspace, job_id)?;
        workspace.updated_at = now;
        save_workspace_file_or_restore(&state.data_root, workspace, durable_snapshot)?;
        Ok(entry)
    }

    pub async fn upsert_job(
        &self,
        state: Arc<EngineState>,
        request: UpsertWatchBotJobRequest,
    ) -> Result<WatchBotPersistedJob, String> {
        self.upsert_job_at(state, request, Utc::now()).await
    }

    pub(super) async fn upsert_job_at(
        &self,
        state: Arc<EngineState>,
        mut request: UpsertWatchBotJobRequest,
        now_utc: chrono::DateTime<Utc>,
    ) -> Result<WatchBotPersistedJob, String> {
        let user_id = sanitize_user_id(&request.user_id);
        let mode = normalize_mode_str(&request.mode);
        let workspace_kind = normalize_workspace_kind(&request.workspace_kind);
        if user_id.is_empty() {
            return Err("사용자 식별자가 필요합니다".to_string());
        }
        normalize_upsert_request(&mut request, &mode, &workspace_kind)?;
        if request.enabled {
            crate::live_orders::require_workspace(&workspace_kind)?;
        }

        let create_intent_key = if request.id.trim().is_empty() {
            match request.client_request_id.as_deref() {
                Some(client_request_id) => Some((
                    client_request_id.to_string(),
                    super::api::upsert_request_digest(&request, &user_id, &mode, &workspace_kind)?,
                )),
                None => None,
            }
        } else {
            None
        };

        let now = now_utc.to_rfc3339();
        let key = workspace_key(&user_id, &mode, &workspace_kind);
        let persisted = {
            let mut guard = self.inner.lock().await;
            let peers = fingerprint_peers(&guard, &key, &request.id, request.dry_run);
            let workspace =
                available_workspace_mut(&mut guard, &key, &user_id, &mode, &workspace_kind)?;

            if let Some((client_request_id, request_digest)) = create_intent_key.as_ref() {
                if let Some(intent) = workspace.create_intents.iter().find(|record| {
                    record.client_request_id == *client_request_id
                        && super::api::is_create_intent_active(record, now_utc)
                }) {
                    if intent.request_digest != *request_digest {
                        return Err(super::api::CLIENT_REQUEST_ID_CONFLICT_ERR.to_string());
                    }
                    if let Some(existing_job) = workspace
                        .jobs
                        .iter()
                        .find(|job| job.config.id == intent.job_id)
                        .cloned()
                    {
                        return Ok(existing_job);
                    }
                    return Err(super::api::CLIENT_REQUEST_ID_DELETED_ERR.to_string());
                }
            }

            let durable_snapshot = workspace.clone();

            let existing = workspace
                .jobs
                .iter()
                .find(|job| !request.id.is_empty() && job.config.id == request.id)
                .cloned();
            let was_enabled = existing
                .as_ref()
                .is_some_and(|current| current.config.enabled);
            let previous_strategy_id = existing
                .as_ref()
                .map(|current| current.config.strategy_id.clone());
            if let Some(current) = existing.as_ref() {
                let account = super::fill_runtime::live_execution_account_scope(
                    &state,
                    &request.execution_provider,
                );
                let money = resolve_job_money(&request.stocks)?;
                super::ownership::validate_execution_scope_change(
                    current,
                    &request.execution_provider,
                    &request.execution_profile,
                    &account,
                    money.currency,
                )?;
                super::ownership::validate_stock_removal(current, &request.stocks)?;
            }
            let mut existing = build_upserted_job(existing, request, &now);
            // 실행 중 편집(같은 전략 id)은 기존 스냅샷을 해시 검증해 보존하고,
            // 신규·비활성 편집·전략 변경은 디스크에서 새로 고정한다.
            if was_enabled && previous_strategy_id.as_deref() == Some(existing.config.strategy_id.as_str()) {
                super::decision::preserve_or_capture_strategy_snapshot(&state, &mut existing.config)?;
            } else {
                super::decision::capture_strategy_snapshot(&state, &mut existing.config)?;
            }
            super::decision::validate_moving_average_periods(&state, &existing.config)?;
            super::market::validate_config_market_session(&existing.config)?;
            existing.runtime.max_daily_buys_per_symbol = super::protect_ledger::settings(&resolve_job_runtime(&state, &existing.config)?).1;
            super::fingerprint::validate_duplicate(&state, &existing, &peers)?;
            if existing.config.enabled {
                crate::live_orders::require_workspace(&workspace_kind)?;
                super::decision::validate_session_activation(&state, &existing.config)?;
                super::decision::validate_minute_reproducibility_activation(&state, &existing.config)?;
                super::decision::validate_dry_run_live_only_activation(&state, &existing.config)?;
                super::fill_runtime::validate_fill_entrypoint_startability(&state, &existing)?;
                existing.config.benchmark_resolutions =
                    benchmark_capability_snapshot(&state, &existing.config)?;
            } else {
                existing.config.benchmark_resolutions.clear();
            }
            if existing.config.enabled && !was_enabled {
                super::observation::explicit_start(
                    &mut existing,
                    false,
                    now_utc.timestamp_millis(),
                )?;
            } else {
                super::observation::refresh_requirements(&mut existing)?;
            }

            existing.runtime.buy_halt = None;
            workspace.user_id = user_id.clone();
            workspace.mode = mode.clone();
            workspace.workspace_kind = workspace_kind.clone();
            workspace.updated_at = now.clone();
            if let Some((client_request_id, request_digest)) = create_intent_key {
                super::api::prune_expired_create_intents(&mut workspace.create_intents, now_utc);
                workspace.create_intents.push(WatchBotCreateIntentRecord {
                    client_request_id,
                    job_id: existing.config.id.clone(),
                    request_digest,
                    created_at: now.clone(),
                });
            }
            let revision = upsert_workspace_job(workspace, existing.clone());
            existing.runtime.state_revision = revision;
            save_workspace_file_or_restore(&state.data_root, workspace, durable_snapshot)?;
            existing
        };

        if persisted.config.enabled {
            self.spawn_job_loop(
                state.clone(),
                &user_id,
                &mode,
                &workspace_kind,
                &persisted.config.id,
            )
            .await?;
            // 즉시 재판단: dry-run 잡은 진입 제한(금액/총자산%/개수) 같은 설정이 바뀌면
            // 다음 cycle을 기다리지 않고 곧바로 한 번 재평가해 새 값을 바로 반영한다.
            // (live 잡은 의도치 않은 주문을 피해 기존 주기 / run-now 확인 흐름을 유지.)
            if persisted.config.dry_run {
                let _ = self
                    .evaluate_job_once(
                        state,
                        &user_id,
                        &mode,
                        &workspace_kind,
                        &persisted.config.id,
                    )
                    .await;
            }
        } else {
            self.stop_job_with_state(
                state,
                &user_id,
                &mode,
                &workspace_kind,
                &persisted.config.id,
            )
            .await?;
        }
        Ok(persisted)
    }

    pub async fn delete_job(
        &self,
        state: Arc<EngineState>,
        user_id: &str,
        mode: &str,
        workspace_kind: &str,
        job_id: &str,
    ) -> Result<(), String> {
        let key = workspace_key(user_id, mode, workspace_kind);
        let should_restart_on_failure = {
            let guard = self.inner.lock().await;
            if let Some(reason) = workspace_unavailable_reason(&guard, &key, workspace_kind) {
                tracing::warn!(%reason, "watch-bot workspace unavailable");
                return Err("작업 저장소를 사용할 수 없습니다".to_string());
            }
            let workspace = guard
                .workspaces
                .get(&key)
                .ok_or_else(|| "작업을 찾을 수 없습니다".to_string())?;
            let job = workspace
                .jobs
                .iter()
                .find(|job| job.config.id == job_id)
                .ok_or_else(|| "작업을 찾을 수 없습니다".to_string())?;
            // Phase 1 is side-effect free. A rejected delete leaves both the
            // durable runtime state and its task untouched.
            super::ownership::validate_job_deletion(job)?;
            job.config.enabled
        };

        let task_key = runtime_key(user_id, mode, workspace_kind, job_id);
        if let Some(handle) = self.tasks.lock().await.remove(&task_key) {
            handle.abort();
            // Joining cancellation also releases this task's cache owner.
            let _ = handle.await;
        }
        self.event_senders.lock().await.remove(&task_key);

        let delete_result = {
            let mut guard = self.inner.lock().await;
            let workspace =
                available_workspace_mut(&mut guard, &key, user_id, mode, workspace_kind)?;
            let durable_snapshot = workspace.clone();
            // Phase 2 closes the race with the stopped task and re-runs the
            // ownership gate immediately before the durable tombstone/delete.
            delete_job_from_workspace(workspace, job_id).and_then(|_| {
                save_workspace_file_or_restore(&state.data_root, workspace, durable_snapshot)
            })
        };
        if let Err(error) = delete_result {
            if should_restart_on_failure {
                self.spawn_job_loop(state, user_id, mode, workspace_kind, job_id)
                    .await?;
            }
            return Err(error);
        }
        Ok(())
    }

    pub async fn start_job(
        &self,
        state: Arc<EngineState>,
        user_id: &str,
        mode: &str,
        workspace_kind: &str,
        job_id: &str,
        live_confirmed: bool,
        execution_provider: &str,
        execution_profile: &str,
    ) -> Result<WatchBotPersistedJob, String> {
        crate::live_orders::require_workspace(workspace_kind)?;
        if normalize_execution_provider(execution_provider).is_empty() {
            return Err(
                "주문 증권사를 선택해야 합니다".to_string(),
            );
        }
        let key = workspace_key(user_id, mode, workspace_kind);
        let job_to_return = {
            let mut guard = self.inner.lock().await;
            let dry_run = workspace_kind == WATCH_BOT_WORKSPACE_KIND_DRY_RUN;
            let peers = fingerprint_peers(&guard, &key, job_id, dry_run);
            let workspace =
                available_workspace_mut(&mut guard, &key, user_id, mode, workspace_kind)?;
            let durable_snapshot = workspace.clone();
            let mut staged = workspace.clone();
            let current = staged.jobs.iter().find(|job| job.config.id == job_id)
                .ok_or_else(|| "작업을 찾을 수 없습니다".to_string())?;
            let account = super::fill_runtime::live_execution_account_scope(&state, execution_provider);
            super::api::validate_stock_cap(current.config.stocks.len())?;
            super::api::validate_confirmed_listings(&current.config.stocks)?;
            let money = resolve_job_money(&current.config.stocks)?;
            apply_job_execution_selection(&mut staged, job_id, execution_provider, execution_profile, &account, money.currency)?;
            // 시작(비활성→활성)은 모든 검증보다 먼저 디스크에서 새 스냅샷을 고정한다.
            {
                let job = staged.jobs.iter_mut().find(|job| job.config.id == job_id).unwrap();
                if job.config.enabled {
                    // 이미 실행 중인 작업의 재시작 요청은 고정된 스냅샷을 바꾸지 않는다.
                    super::decision::preserve_or_capture_strategy_snapshot(&state, &mut job.config)?;
                } else {
                    super::decision::capture_strategy_snapshot(&state, &mut job.config)?;
                }
            }
            let candidate = staged.jobs.iter().find(|job| job.config.id == job_id).unwrap().clone();
            super::fingerprint::validate_duplicate(&state, &candidate, &peers)?;
            super::decision::validate_moving_average_periods(&state, &candidate.config)?;
            super::decision::validate_session_activation(&state, &candidate.config)?;
            super::decision::validate_minute_reproducibility_activation(&state, &candidate.config)?;
            super::decision::validate_dry_run_live_only_activation(&state, &candidate.config)?;
            super::fill_runtime::validate_fill_entrypoint_startability(&state, &candidate)?;
            let benchmark_resolutions = benchmark_capability_snapshot(&state, &candidate.config)?;
            let job = staged.jobs.iter_mut().find(|job| job.config.id == job_id).unwrap();
            job.config.benchmark_resolutions = benchmark_resolutions;
            job.runtime.max_daily_buys_per_symbol = super::protect_ledger::settings(&resolve_job_runtime(&state, &job.config)?).1;
            job.runtime.buy_halt = None;
            let snapshot = start_job_in_workspace(&mut staged, mode, job_id, live_confirmed)?;
            *workspace = staged;
            save_workspace_file_or_restore(&state.data_root, workspace, durable_snapshot)?;
            snapshot
        };
        let task_key = runtime_key(user_id, mode, workspace_kind, job_id);
        if let Err(error) = clear_emergency_stop_intent(&state.data_root, &task_key) {
            tracing::warn!(%error, "watch-bot emergency stop-intent clear failed after start save");
            self.inner.lock().await.unavailable_workspaces.insert(
                key,
                format!(
                    "잡 시작 상태는 저장했지만 emergency stop-intent를 회수하지 못해 기동을 차단했습니다: {error}"
                ),
            );
            return Err(
                "작업 시작 상태는 저장했지만 긴급 중지 기록을 지우지 못해 작업을 시작하지 않았습니다"
                    .to_string(),
            );
        }
        self.spawn_job_loop(state, user_id, mode, workspace_kind, job_id)
            .await?;
        Ok(job_to_return)
    }

    pub async fn stop_job_with_state(
        &self,
        state: Arc<EngineState>,
        user_id: &str,
        mode: &str,
        workspace_kind: &str,
        job_id: &str,
    ) -> Result<WatchBotPersistedJob, String> {
        self.stop_job_task_first(&state.data_root, user_id, mode, workspace_kind, job_id)
            .await
    }

    pub(super) async fn stop_job_task_first(
        &self,
        data_root: &str,
        user_id: &str,
        mode: &str,
        workspace_kind: &str,
        job_id: &str,
    ) -> Result<WatchBotPersistedJob, String> {
        let key = workspace_key(user_id, mode, workspace_kind);
        let task_key = runtime_key(user_id, mode, workspace_kind, job_id);

        let missing_reason = {
            let guard = self.inner.lock().await;
            match guard.workspaces.get(&key) {
                Some(workspace) if workspace.jobs.iter().any(|job| job.config.id == job_id) => None,
                Some(_) => Some("작업을 찾을 수 없습니다".to_string()),
                None => Some(
                    if let Some(reason) = workspace_unavailable_reason(&guard, &key, workspace_kind)
                    {
                        tracing::warn!(%reason, "watch-bot workspace unavailable before stop");
                        "작업 저장소를 사용할 수 없어 작업을 확인하지 못했습니다".to_string()
                    } else {
                        "작업을 찾을 수 없습니다".to_string()
                    },
                ),
            }
        };
        if let Some(reason) = missing_reason {
            return Err(reason);
        }

        // Persist the operator's exact stop intent before changing the live
        // task. If the process dies after this fsync, bootstrap blocks the job
        // even while the workspace still says enabled=true.
        let stop_intent_result = save_emergency_stop_intent(data_root, &task_key);
        if let Some(handle) = self.tasks.lock().await.remove(&task_key) {
            handle.abort();
            // Release follows the task lifetime even if the durable stop fails.
            let _ = handle.await;
        }
        self.event_senders.lock().await.remove(&task_key);

        // The aborted caller may have detached a durable save/publication.
        // Wait outside the manager mutex, then read the newly published state.
        let lock_identity = empty_workspace(user_id, mode, workspace_kind);
        let _commit = acquire_workspace_commit(data_root, &lock_identity).await;
        let durable_result = {
            let mut guard = self.inner.lock().await;
            let unavailable =
                workspace_unavailable_reason(&guard, &key, workspace_kind).map(str::to_string);
            match guard.workspaces.get_mut(&key) {
                Some(workspace) => {
                    let durable_snapshot = workspace.clone();
                    stop_job_in_workspace(workspace, job_id).and_then(|snapshot| {
                        save_workspace_file_or_restore_locked(
                            data_root,
                            workspace,
                            durable_snapshot,
                        )
                        .map(|()| snapshot)
                    })
                }
                None => Err(if let Some(reason) = unavailable.as_deref() {
                    tracing::warn!(%job_id, %reason, "workspace unavailable after task stop");
                    "작업 저장소를 사용할 수 없어 비활성 상태를 저장하지 못했습니다".to_string()
                } else {
                    tracing::warn!(%job_id, "job not found after task stop");
                    "작업을 찾을 수 없습니다".to_string()
                }),
            }
        };
        match durable_result {
            Ok(snapshot) => {
                // The disabled workspace is now authoritative. Clear whether
                // the marker write reported success or failed after rename;
                // NotFound is an idempotent success. If marker creation itself
                // failed, a best-effort clear cannot weaken the durable
                // disabled workspace and must not turn the completed stop into
                // an error merely because the marker path is unavailable.
                let clear_result = clear_emergency_stop_intent(data_root, &task_key);
                if stop_intent_result.is_ok() {
                    if let Err(error) = clear_result {
                        tracing::warn!(%error, "watch-bot emergency stop-intent clear failed after stop save");
                        self.inner.lock().await.unavailable_workspaces.insert(
                            key,
                            format!(
                                "durable 비활성 저장 뒤 emergency stop-intent 회수에 실패했습니다: {error}"
                            ),
                        );
                        return Err(
                            "작업 중지와 중지 상태 저장은 마쳤지만 긴급 중지 기록을 지우지 못했습니다"
                                .to_string(),
                        );
                    }
                }
                Ok(snapshot)
            }
            Err(workspace_error) => {
                let reason = match &stop_intent_result {
                    Ok(()) => format!(
                        "workspace 비활성 저장 실패 전에 durable emergency stop-intent를 기록했습니다: {workspace_error}"
                    ),
                    Err(stop_intent_error) => format!(
                        "치명적 stop durability failure (unready): workspace={workspace_error}; stop-intent={stop_intent_error}"
                    ),
                };
                tracing::warn!(%reason, "watch-bot stop durability failure");
                self.inner
                    .lock()
                    .await
                    .unavailable_workspaces
                    .insert(key, reason.clone());
                match stop_intent_result {
                    Ok(()) => Err(
                        "작업은 멈췄고 재시작 차단 기록도 남겼지만 중지 상태 저장은 실패했습니다"
                            .to_string(),
                    ),
                    Err(_) => Err(
                        "작업은 멈췄지만 중지 상태와 재시작 차단 기록을 모두 저장하지 못해 작업 저장소 사용을 막았습니다"
                            .to_string(),
                    ),
                }
            }
        }
    }

    pub async fn run_job_now(
        &self,
        state: Arc<EngineState>,
        user_id: &str,
        mode: &str,
        workspace_kind: &str,
        job_id: &str,
        live_confirmed: bool,
        execution_provider: &str,
        execution_profile: &str,
    ) -> Result<WatchBotPersistedJob, String> {
        crate::live_orders::require_workspace(workspace_kind)?;
        if normalize_execution_provider(execution_provider).is_empty() {
            return Err(
                "주문 증권사를 선택해야 합니다".to_string(),
            );
        }
        let snapshot = self
            .get_job(user_id, mode, workspace_kind, job_id)
            .await
            .ok_or_else(|| "작업을 찾을 수 없습니다".to_string())?;
        super::api::validate_stock_cap(snapshot.config.stocks.len())?;
        super::api::validate_confirmed_listings(&snapshot.config.stocks)?;
        super::decision::validate_moving_average_periods(&state, &snapshot.config)?;
        super::decision::validate_session_activation(&state, &snapshot.config)?;
        super::decision::validate_minute_reproducibility_activation(&state, &snapshot.config)?;
        super::decision::validate_dry_run_live_only_activation(&state, &snapshot.config)?;
        super::fill_runtime::validate_fill_entrypoint_startability(&state, &snapshot)?;
        let benchmark_resolutions = benchmark_capability_snapshot(&state, &snapshot.config)?;
        if normalize_mode_str(mode) == "prod" && !snapshot.config.dry_run && !live_confirmed {
            return Err(
                "실전 자동매매 즉시 실행 확인이 필요합니다".to_string(),
            );
        }
        let key = workspace_key(user_id, mode, workspace_kind);
        {
            let mut guard = self.inner.lock().await;
            let workspace =
                available_workspace_mut(&mut guard, &key, user_id, mode, workspace_kind)?;
            let durable_snapshot = workspace.clone();
            let account =
                super::fill_runtime::live_execution_account_scope(&state, execution_provider);
            let money = resolve_job_money(&snapshot.config.stocks)?;
            let execution_selection_changed = apply_job_execution_selection(
                workspace,
                job_id,
                execution_provider,
                execution_profile,
                &account,
                money.currency,
            )?;
            if let Some(job) = workspace
                .jobs
                .iter_mut()
                .find(|job| job.config.id == job_id)
            {
                job.config.benchmark_resolutions = benchmark_resolutions;
            }
            if prepare_job_run_now(workspace, job_id) || execution_selection_changed {
                workspace.updated_at = now_rfc3339();
                save_workspace_file_or_restore(&state.data_root, workspace, durable_snapshot)?;
            }
        }
        self.evaluate_job_once(state, user_id, mode, workspace_kind, job_id)
            .await?;
        self.get_job(user_id, mode, workspace_kind, job_id)
            .await
            .ok_or_else(|| "작업을 찾을 수 없습니다".to_string())
    }

    pub async fn set_kill_switch(
        &self,
        state: Arc<EngineState>,
        user_id: &str,
        mode: &str,
        workspace_kind: &str,
        enabled: bool,
    ) -> Result<WatchBotWorkspaceFile, String> {
        let key = workspace_key(user_id, mode, workspace_kind);
        let mut guard = self.inner.lock().await;
        let workspace = available_workspace_mut(&mut guard, &key, user_id, mode, workspace_kind)?;
        let durable_snapshot = workspace.clone();
        let snapshot = apply_kill_switch(workspace, enabled);
        save_workspace_file_or_restore(&state.data_root, workspace, durable_snapshot)?;
        Ok(snapshot)
    }

    pub async fn update_settings(
        &self,
        state: Arc<EngineState>,
        request: WorkspaceSettingsRequest,
    ) -> Result<WatchBotWorkspaceSettingsResponse, String> {
        let user_id = sanitize_user_id(&request.user_id);
        let mode = normalize_mode_str(&request.mode);
        let workspace_kind = normalize_workspace_kind(&request.workspace_kind);
        let key = workspace_key(&user_id, &mode, &workspace_kind);
        let mut guard = self.inner.lock().await;
        let workspace =
            available_workspace_mut(&mut guard, &key, &user_id, &mode, &workspace_kind)?;
        let durable_snapshot = workspace.clone();
        apply_workspace_settings_request(workspace, &request);
        save_workspace_file_or_restore(&state.data_root, workspace, durable_snapshot)?;
        Ok(build_settings_response(
            &user_id,
            &mode,
            &workspace_kind,
            workspace.settings.clone(),
        ))
    }

    pub(super) async fn workspace_snapshot(
        &self,
        user_id: &str,
        mode: &str,
        workspace_kind: &str,
    ) -> WatchBotWorkspaceFile {
        self.inner
            .lock()
            .await
            .workspaces
            .get(&workspace_key(user_id, mode, workspace_kind))
            .cloned()
            .unwrap_or_else(|| empty_workspace(user_id, mode, workspace_kind))
    }

    async fn workspace_snapshot_checked(
        &self,
        user_id: &str,
        mode: &str,
        workspace_kind: &str,
    ) -> Result<WatchBotWorkspaceFile, String> {
        let key = workspace_key(user_id, mode, workspace_kind);
        let guard = self.inner.lock().await;
        if let Some(reason) = workspace_unavailable_reason(&guard, &key, workspace_kind) {
            tracing::warn!(%reason, "watch-bot workspace unavailable");
            return Err("작업 저장소를 사용할 수 없습니다".to_string());
        }
        Ok(guard
            .workspaces
            .get(&key)
            .cloned()
            .unwrap_or_else(|| empty_workspace(user_id, mode, workspace_kind)))
    }

    async fn spawn_job_loop(
        &self,
        state: Arc<EngineState>,
        user_id: &str,
        mode: &str,
        workspace_kind: &str,
        job_id: &str,
    ) -> Result<(), String> {
        crate::live_orders::require_workspace(workspace_kind)?;
        let key = runtime_key(user_id, mode, workspace_kind, job_id);
        let mut tasks = self.tasks.lock().await;
        let Some(job) = self.get_job(user_id, mode, workspace_kind, job_id).await
            .filter(|job| job.config.enabled) else { return Ok(()) };
        let stocks = super::ownership::effective_stocks_with_protected(&job);
        let config = WatchBotJobConfig { stocks, ..job.config };
        let protected = super::history::job_protection_keys(&state, &config);
        if let Some(handle) = tasks.get(&key).filter(|handle| !handle.is_finished()) {
            let runs = CACHE_PROTECTION_RUNS.lock().unwrap_or_else(|e| e.into_inner());
            if runs.contains(&handle.id()) {
                super::history::sync_job_protection(&state.data_root, &cache_protection_id(job_id, handle.id()), &protected);
            }
            return Ok(());
        }
        let manager = self.clone();
        let user_id = user_id.to_string();
        let mode = normalize_mode_str(mode);
        let workspace_kind = normalize_workspace_kind(workspace_kind);
        let job_id = job_id.to_string();
        let root = state.data_root.clone();
        let (owner_tx, owner_rx) = tokio::sync::oneshot::channel::<JobCacheProtection>();
        let handle = tokio::spawn(async move {
            // The channel retains the drop guard even if cancelled before poll.
            let Ok(_cache_owner) = owner_rx.await else { return };
            manager
                .run_job_loop(state, user_id, mode, workspace_kind, job_id)
                .await;
        });
        let task_id = handle.id();
        let protection = JobCacheProtection { root, owner: cache_protection_id(&config.id, task_id), task_id };
        CACHE_PROTECTION_RUNS.lock().unwrap_or_else(|e| e.into_inner()).insert(task_id);
        super::history::sync_job_protection(&protection.root, &protection.owner, &protected);
        tasks.insert(key, handle);
        let _ = owner_tx.send(protection);
        Ok(())
    }
}

#[cfg(test)]
mod journal_reference_tests {
    use super::screenshot_reference_allowed;

    #[test]
    fn screenshot_references_are_http_or_repository_relative_only() {
        for allowed in [
            "docs/evidence/chart.png",
            "artifacts/run-1/screen.webp",
            "https://example.com/chart.png",
            "http://127.0.0.1/evidence.png",
        ] {
            assert!(screenshot_reference_allowed(allowed), "{allowed}");
        }
        for rejected in [
            "javascript:alert(1)",
            "file:///etc/passwd",
            "/etc/passwd",
            "../outside.png",
            "docs/../../outside.png",
            r"..\outside.png",
            "~/private.png",
            "C:\\private.png",
        ] {
            assert!(!screenshot_reference_allowed(rejected), "{rejected}");
        }
    }
}

#[cfg(test)]
mod runtime_safety_tests {
    use super::*;

    fn isolated_path(label: &str) -> crate::test_temp::TestTempDir {
        crate::test_temp::TestTempDir::new(&format!("mytradingdesk-{label}"))
    }

    fn enabled_job(job_id: &str) -> WatchBotPersistedJob {
        let mut job: WatchBotPersistedJob = serde_json::from_value(serde_json::json!({
            "currency": "KRW",
            "money_scale": 1,
            "config": {
                "id": job_id,
                "name": "runtime safety",
                "strategy_name": "strategy",
                "dry_run": false,
                "execution_provider": "kis",
                "execution_profile": "prod"
            }
        }))
        .expect("minimal persisted job");
        job.config.enabled = true;
        job.runtime.status = "running".to_string();
        job
    }

    #[tokio::test]
    async fn wb_base_job_owns_its_period_and_repair_cache_until_task_exit() {
        use serde_json::json;

        let test_temp = isolated_path("wb-base-chart-protection");
        let root = test_temp.path().join("data");
        let data = root.to_str().unwrap();
        let state = Arc::new(EngineState {
            data_root: data.into(),
            gateway_internal_url: "http://127.0.0.1:0".into(),
            ..Default::default()
        });
        let catalog = crate::us_master::catalog_path(data);
        std::fs::create_dir_all(catalog.parent().unwrap()).unwrap();
        std::fs::write(catalog, json!({
            "synced_at":"2026-01-15T14:45:00Z", "sources":[],
            "counts":{"total":1,"eligible":1,"excluded":0,"by_exchange":{},"by_security_type":{},"by_exclude_reason":{},"eligible_by_exchcd":{}},
            "symbols":[{"symbol":"AAPL","raw_symbol":"AAPL","exchange":"NAS","exchange_id":"22",
                "exchange_name":"NASDAQ","name_ko":"fixture","name_en":"fixture","security_type":"2",
                "currency":"USD","industry_code":"","tick_size_type":"","classification":"",
                "exchcd":"82","eligible":true}]
        }).to_string()).unwrap();
        let manager = &state.watch_bot;
        let (user, mode, kind, job_id) = ("fixture", "dry_run", WATCH_BOT_WORKSPACE_KIND_DRY_RUN, "cache-job");
        let key = workspace_key(user, mode, kind);
        let task_key = runtime_key(user, mode, kind, job_id);
        let mut workspace = empty_workspace(user, mode, kind);
        let mut job = enabled_job(job_id);
        job.config.dry_run = true;
        job.config.market_session = Some("regular".into());
        job.config.signal_timeframe = "5m".into();
        job.config.stocks = serde_json::from_value(json!([{"code":"AAPL","exchange":"NAS"}])).unwrap();
        job.config.builder_state = Some(json!({"algorithm":{"graph":{
            "entryTrigger":"bar_close", "nodes":[
                {"id":"trigger","kind":"trigger","data":{"trigger":"bar_close"}},
                {"id":"buy","kind":"action","data":{"action":"buy"}},
                {"id":"beta","kind":"indicator","data":{"indicator_id":"beta","benchmark_target":"spx",
                    "series_timeframe":"1d","params":{"period":2}}}
            ], "edges":[{"source":"trigger","target":"buy"}]
        }}}));
        let protected = super::super::history::job_protection_keys(&state, &job.config);
        assert!(protected.iter().any(|key| key.symbol == "SPI@SPX" && key.timeframe == "D"));
        let history = root.join("history-cache");
        std::fs::create_dir_all(&history).unwrap();
        let paths = ["5m", "1m"].map(|timeframe| {
            // WTS #125: the 5m input reads the chronological line; the 1m repair key stays on
            // the selected-session order coordinate.
            let key = if timeframe == "1m" {
                super::super::history::order_coordinate(data, "AAPL", "self", timeframe, "regular").unwrap()
            } else {
                super::super::history::coordinate(data, "AAPL", "self", timeframe, "regular").unwrap()
            };
            assert!(protected.contains(&key));
            let id = crate::calendar_contract::hash(&serde_json::to_vec(&key).unwrap());
            history.join(format!("{id}.json"))
        });
        workspace.jobs.push(job);
        manager.inner.lock().await.workspaces.insert(key.clone(), workspace);
        let limit = 4 * 1024 * 1024 * 1024_u64;
        let seed = || for path in &paths {
            std::fs::File::create(path).unwrap().set_len(limit / 2 + 1).unwrap();
        };
        let check_protected = || {
            let status = crate::history_cache::history_cache_status(data);
            assert_eq!((status.limit_bytes, status.protected_bytes), (limit, limit + 2));
            assert!(status.protected_overflow && paths.iter().all(|path| path.is_file()));
        };
        let check_released = || {
            let status = crate::history_cache::history_cache_status(data);
            assert_eq!(status.protected_bytes, 0);
            assert!(!status.budget_overflow);
            assert_eq!(paths.iter().filter(|path| path.is_file()).count(), 1);
        };

        seed();
        manager.spawn_job_loop(state.clone(), user, mode, kind, job_id).await.unwrap();
        check_protected();
        manager.stop_job_task_first(data, user, mode, kind, job_id).await.unwrap();
        check_released();

        seed();
        manager.inner.lock().await.workspaces.get_mut(&key).unwrap().jobs[0].config.enabled = true;
        manager.spawn_job_loop(state.clone(), user, mode, kind, job_id).await.unwrap();
        check_protected();
        manager.inner.lock().await.workspaces.get_mut(&key).unwrap().jobs[0].config.enabled = false;
        tokio::time::timeout(std::time::Duration::from_secs(3), async {
            while manager.tasks.lock().await.contains_key(&task_key)
                || crate::history_cache::history_cache_status(data).protected_bytes > 0
            {
                tokio::task::yield_now().await;
            }
        }).await.unwrap();
        check_released();
    }

    #[tokio::test]
    async fn kind_unavailable_bootstrap_keeps_known_state_but_starts_no_jobs() {
        let test_temp = isolated_path("kind-bootstrap-gate");
        let root = test_temp.path().join("data");
        let mut workspace =
            empty_workspace("operator", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER);
        workspace.jobs.push(enabled_job("blocked-bootstrap"));
        save_workspace_file(root.to_str().unwrap(), &workspace).unwrap();
        let base = root.join("auto-trading").join("watch-jobs-live-order");
        std::fs::write(base.join("unenumerable-entry"), b"not a directory").unwrap();

        let mut engine = EngineState::default();
        engine.data_root = root.to_string_lossy().into_owned();
        let manager = engine.watch_bot.clone();
        manager.bootstrap(Arc::new(engine)).await;

        assert!(manager.tasks.lock().await.is_empty());
        let guard = manager.inner.lock().await;
        assert!(guard
            .unavailable_workspace_kinds
            .contains_key(WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER));
        let loaded = guard
            .workspaces
            .get(&workspace_key(
                "operator",
                "prod",
                WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
            ))
            .expect("known-good workspace remains available for emergency stop");
        assert!(loaded.jobs[0].config.enabled);
        assert_eq!(loaded.jobs[0].runtime.status, "running");
        drop(guard);
    }

    #[tokio::test]
    async fn exact_alias_ambiguity_starts_no_jobs_and_selects_no_ledger() {
        let test_temp = isolated_path("exact-alias-bootstrap-gate");
        let root = test_temp.path().join("data");
        let user_id = "a@b.com";
        let kind = WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER;
        let mut workspace = empty_workspace(user_id, "prod", kind);
        workspace.jobs.push(enabled_job("blocked-exact-bootstrap"));
        save_workspace_file(root.to_str().unwrap(), &workspace).unwrap();
        let legacy = root
            .join("auto-trading")
            .join("watch-jobs-live-order")
            .join("a_b_com");
        std::fs::create_dir_all(&legacy).unwrap();
        std::fs::write(
            legacy.join("prod.json"),
            serde_json::to_vec_pretty(&workspace).unwrap(),
        )
        .unwrap();

        let mut engine = EngineState::default();
        engine.data_root = root.to_string_lossy().into_owned();
        let manager = engine.watch_bot.clone();
        manager.bootstrap(Arc::new(engine)).await;

        assert!(manager.tasks.lock().await.is_empty());
        let guard = manager.inner.lock().await;
        let key = workspace_key(user_id, "prod", kind);
        assert!(guard.unavailable_workspaces.contains_key(&key));
        assert!(!guard.workspaces.contains_key(&key));
        drop(guard);
    }

    #[tokio::test]
    async fn emergency_stop_persists_disabled_state_and_clears_intent() {
        let test_temp = isolated_path("emergency-stop");
        let root = test_temp.path().join("data");
        let manager = WatchBotManager::default();
        let user_id = "operator";
        let mode = "prod";
        let kind = WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER;
        let job_id = "emergency-stop-job";
        let mut workspace = empty_workspace(user_id, mode, kind);
        workspace.jobs.push(enabled_job(job_id));
        {
            let mut guard = manager.inner.lock().await;
            guard
                .workspaces
                .insert(workspace_key(user_id, mode, kind), workspace);
            guard.unavailable_workspace_kinds.insert(
                kind.to_string(),
                "synthetic enumeration failure".to_string(),
            );
        }
        let task_key = runtime_key(user_id, mode, kind, job_id);
        manager.tasks.lock().await.insert(
            task_key.clone(),
            tokio::spawn(async { std::future::pending::<()>().await }),
        );

        let stopped = manager
            .stop_job_task_first(root.to_str().unwrap(), user_id, mode, kind, job_id)
            .await
            .unwrap();
        assert!(!stopped.config.enabled);
        assert_eq!(stopped.runtime.status, "stopped");
        assert!(!manager.tasks.lock().await.contains_key(&task_key));
        let reloaded = load_all_workspaces(root.to_str().unwrap());
        assert_eq!(reloaded.workspaces.len(), 1);
        assert!(!reloaded.workspaces[0].jobs[0].config.enabled);
        assert!(!has_emergency_stop_intent(root.to_str().unwrap(), &task_key).unwrap());
    }

    #[tokio::test]
    async fn emergency_stop_rejects_unknown_job_before_marker_or_task_change() {
        let test_temp = isolated_path("emergency-stop-unknown-job");
        let root = test_temp.path().join("data");
        let manager = WatchBotManager::default();
        let user_id = "operator";
        let mode = "prod";
        let kind = WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER;
        let job_id = "missing-job";
        let mut workspace = empty_workspace(user_id, mode, kind);
        workspace.jobs.push(enabled_job("known-job"));
        manager
            .inner
            .lock()
            .await
            .workspaces
            .insert(workspace_key(user_id, mode, kind), workspace);
        let task_key = runtime_key(user_id, mode, kind, job_id);
        manager.tasks.lock().await.insert(
            task_key.clone(),
            tokio::spawn(async { std::future::pending::<()>().await }),
        );

        let error = manager
            .stop_job_task_first(root.to_str().unwrap(), user_id, mode, kind, job_id)
            .await
            .unwrap_err();
        assert!(error.contains("작업을 찾을 수 없습니다"));
        assert!(manager.tasks.lock().await.contains_key(&task_key));
        assert!(!has_emergency_stop_intent(root.to_str().unwrap(), &task_key).unwrap());

        let handle = manager.tasks.lock().await.remove(&task_key).unwrap();
        handle.abort();
    }

    #[tokio::test]
    async fn emergency_stop_continues_when_marker_fails_but_workspace_saves() {
        let test_temp = isolated_path("emergency-stop-marker-failure");
        let root = test_temp.path().join("data");
        let root_text = root.to_string_lossy().to_string();
        let manager = WatchBotManager::default();
        let user_id = "operator";
        let mode = "prod";
        let kind = WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER;
        let job_id = "marker-failure-stop";
        let mut workspace = empty_workspace(user_id, mode, kind);
        workspace.jobs.push(enabled_job(job_id));
        save_workspace_file(&root_text, &workspace).unwrap();
        std::fs::write(
            root.join("auto-trading").join("watch-job-stop-intents"),
            b"not a directory",
        )
        .unwrap();
        manager
            .inner
            .lock()
            .await
            .workspaces
            .insert(workspace_key(user_id, mode, kind), workspace);
        let task_key = runtime_key(user_id, mode, kind, job_id);
        manager.tasks.lock().await.insert(
            task_key.clone(),
            tokio::spawn(async { std::future::pending::<()>().await }),
        );

        let stopped = manager
            .stop_job_task_first(&root_text, user_id, mode, kind, job_id)
            .await
            .unwrap();
        assert!(!stopped.config.enabled);
        assert!(!manager.tasks.lock().await.contains_key(&task_key));
        let reloaded = load_all_workspaces(&root_text);
        assert_eq!(reloaded.workspaces.len(), 1);
        assert!(!reloaded.workspaces[0].jobs[0].config.enabled);
        assert!(!manager
            .inner
            .lock()
            .await
            .unavailable_workspaces
            .contains_key(&workspace_key(user_id, mode, kind)));
    }

    #[tokio::test]
    async fn emergency_stop_reports_durability_failure_without_restarting_task() {
        let test_temp = isolated_path("emergency-stop-write-failure");
        let root_file = test_temp.path().join("data");
        std::fs::write(&root_file, b"not a directory").unwrap();
        let manager = WatchBotManager::default();
        let user_id = "operator";
        let mode = "prod";
        let kind = WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER;
        let job_id = "write-failure-stop";
        let mut workspace = empty_workspace(user_id, mode, kind);
        workspace.jobs.push(enabled_job(job_id));
        manager
            .inner
            .lock()
            .await
            .workspaces
            .insert(workspace_key(user_id, mode, kind), workspace);
        let task_key = runtime_key(user_id, mode, kind, job_id);
        manager.tasks.lock().await.insert(
            task_key.clone(),
            tokio::spawn(async { std::future::pending::<()>().await }),
        );

        let error = manager
            .stop_job_task_first(root_file.to_str().unwrap(), user_id, mode, kind, job_id)
            .await
            .unwrap_err();
        assert!(error.contains("작업은 멈췄지만"));
        assert!(error.contains("모두 저장하지 못해"));
        assert!(error.contains("사용을 막았습니다"));
        assert!(!manager.tasks.lock().await.contains_key(&task_key));
        let guard = manager.inner.lock().await;
        assert!(
            guard.workspaces[&workspace_key(user_id, mode, kind)].jobs[0]
                .config
                .enabled
        );
        assert!(guard
            .unavailable_workspaces
            .contains_key(&workspace_key(user_id, mode, kind)));
        drop(guard);
        std::fs::remove_file(root_file).unwrap();
    }

    #[tokio::test]
    async fn emergency_stop_intent_survives_workspace_crash_window_until_state_is_durable() {
        let test_temp = isolated_path("emergency-stop-intent");
        let root = test_temp.path().join("data");
        let root_text = root.to_string_lossy().to_string();
        let user_id = "operator";
        let mode = "prod";
        let kind = WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER;
        let job_id = "restart-safe-stop";
        let mut workspace = empty_workspace(user_id, mode, kind);
        workspace.jobs.push(enabled_job(job_id));
        save_workspace_file(&root_text, &workspace).unwrap();
        let workspace_path =
            super::super::persistence::workspace_file_path(&root_text, user_id, mode, kind);
        // N9-6 runtime commits use content-addressed delta files rather than the
        // full workspace `.json.tmp`. Block that exact durable boundary so the
        // crash-window test continues to exercise a real write failure.
        let blocked_delta_dir = workspace_path.with_extension("json.deltas");
        std::fs::write(&blocked_delta_dir, b"not-a-directory").unwrap();

        let manager = WatchBotManager::default();
        manager
            .inner
            .lock()
            .await
            .workspaces
            .insert(workspace_key(user_id, mode, kind), workspace);
        let task_key = runtime_key(user_id, mode, kind, job_id);
        manager.tasks.lock().await.insert(
            task_key.clone(),
            tokio::spawn(async { std::future::pending::<()>().await }),
        );

        let error = manager
            .stop_job_task_first(&root_text, user_id, mode, kind, job_id)
            .await
            .unwrap_err();
        assert!(error.contains("재시작 차단 기록도 남겼지만"));
        assert!(has_emergency_stop_intent(&root_text, &task_key).unwrap());
        assert!(!manager.tasks.lock().await.contains_key(&task_key));

        let mut blocked_engine = EngineState::default();
        blocked_engine.data_root = root_text.clone();
        let blocked_manager = blocked_engine.watch_bot.clone();
        blocked_manager.bootstrap(Arc::new(blocked_engine)).await;
        assert!(blocked_manager.tasks.lock().await.is_empty());
        assert!(has_emergency_stop_intent(&root_text, &task_key).unwrap());

        std::fs::remove_file(&blocked_delta_dir).unwrap();
        let mut recovered_engine = EngineState::default();
        recovered_engine.data_root = root_text.clone();
        let recovered_manager = recovered_engine.watch_bot.clone();
        recovered_manager
            .bootstrap(Arc::new(recovered_engine))
            .await;
        assert!(recovered_manager.tasks.lock().await.is_empty());
        assert!(!has_emergency_stop_intent(&root_text, &task_key).unwrap());
        let reloaded = load_all_workspaces(&root_text);
        assert_eq!(reloaded.workspaces.len(), 1);
        assert!(!reloaded.workspaces[0].jobs[0].config.enabled);
    }
}
