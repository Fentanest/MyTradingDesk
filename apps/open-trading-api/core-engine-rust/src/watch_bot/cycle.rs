//! Watch-bot timer/event arbitration loop.
//! N9-13 measures the unchanged poll body through final persistence; retry waits
//! remain in logical remainder. Timing just the successful attempt was rejected.
//!
//! F6 integrity conclusion: one graph may own all six evaluation entrypoints.
//! Polling dispatches only bar/session triggers while quote and fill supervisors
//! register independently and feed exact live events. Synthesizing ticks/fills
//! from a polling cycle was rejected; `position_closed` is derived only from an
//! owned sell fill that changes strategy quantity from positive to zero.
//! W-R04 persists runtime-event candidates under a per-workspace commit guard
//! without holding the manager mutex; readers keep seeing the last durable state
//! until fsync succeeds and the candidate is published. W-R04-b moves that
//! save-to-publish tail into a detached completion task, so aborting a job loop
//! cannot cancel publication. W-R04-c replays disk under the same commit guard
//! if publication detects changed/unavailable memory. Only failed recovery adds
//! an unavailable gate; a successful replay preserves existing safety gates.

use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::Arc;

use crate::state::EngineState;

use super::*;

const MAX_EVALUATION_CONTENTION_RETRIES: u32 = 4;
const MAX_EVENT_CONTENTION_RETRIES: u32 = 4;

#[cfg(test)]
mod metrics_fixture;

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
enum EventContentionAction {
    Retry(std::time::Duration),
    Cooldown,
}

pub(super) struct ObservationScope<'a> {
    pub(super) data_root: &'a str,
    pub(super) user_id: &'a str,
    pub(super) mode: &'a str,
    pub(super) workspace_kind: &'a str,
    pub(super) job_id: &'a str,
}

fn contention_backoff(attempt: u32) -> std::time::Duration {
    std::time::Duration::from_millis((10u64 << attempt.min(5)).min(250))
}

fn event_contention_action(
    _durable_head: &WatchBotRuntimeEventRecord,
    attempt: u32,
) -> EventContentionAction {
    if attempt < MAX_EVENT_CONTENTION_RETRIES {
        EventContentionAction::Retry(contention_backoff(attempt))
    } else {
        EventContentionAction::Cooldown
    }
}

fn next_evaluation_delay(interval_seconds: u64, contention_exhausted: bool) -> std::time::Duration {
    let _ = contention_exhausted;
    std::time::Duration::from_secs(interval_seconds.max(MIN_INTERVAL_SECONDS))
}

fn evaluation_contention_telemetry(
    contention_exhausted: bool,
    contention_attempt: u32,
) -> (&'static str, &'static str, u64) {
    if contention_exhausted {
        (
            "degraded",
            "동시 저장이 겹쳐 이번 평가를 다음 주기로 미뤘습니다.",
            u64::from(contention_attempt),
        )
    } else {
        (
            "running",
            "평가 정상",
            u64::from(contention_attempt),
        )
    }
}

impl WatchBotManager {
    pub(super) async fn enqueue_minute_repair(
        &self, scope: &ObservationScope<'_>, coordinate: &crate::series_fetch::freshness::MinuteCoordinate,
        through: i64, at: chrono::DateTime<chrono::Utc>,
    ) {
        let key = runtime_key(scope.user_id, scope.mode, scope.workspace_kind, scope.job_id);
        let ingress = self.event_senders.lock().await.get(&key).cloned();
        if let (Some(ingress), Some(event)) = (ingress, super::event_runtime::continuity_wakeup(
            super::event_runtime::REPAIR_WAKEUP, coordinate.market, &coordinate.session, &coordinate.symbol, through, at,
        )) {
            // The current evaluation owns the receiver. It cannot wait for
            // headroom in its own queue; the normal poll remains the fallback.
            if let Err(error) = ingress.sender.try_send(event) {
                if matches!(error, tokio::sync::mpsc::error::TrySendError::Full(_)) {
                    ingress.saturations.fetch_add(1, Ordering::Relaxed);
                }
                tracing::warn!(job_id = scope.job_id, %error, "minute repair wake-up could not enter runtime queue");
            }
        }
    }

    pub(super) async fn run_job_loop(
        &self,
        state: Arc<EngineState>,
        user_id: String,
        mode: String,
        workspace_kind: String,
        job_id: String,
    ) {
        let task_key = runtime_key(&user_id, &mode, &workspace_kind, &job_id);
        let (event_tx, mut event_rx) =
            tokio::sync::mpsc::channel(super::event_runtime::MAX_RUNTIME_EVENT_QUEUE);
        let ingress = RuntimeEventIngress {
            sender: event_tx,
            saturations: Arc::new(AtomicU64::new(0)),
        };
        self.event_senders
            .lock()
            .await
            .insert(task_key.clone(), ingress.clone());
        let mut event_queue = super::event_runtime::RuntimeEventQueue::default();
        let mut reported_saturations = 0u64;
        let mut reported_coalesced = 0u64;
        let mut next_poll = tokio::time::Instant::now();
        let mut quote_source: Option<super::quote_runtime::QuoteSourceTask> = None;
        let mut fill_source: Option<super::fill_runtime::FillSourceTask> = None;
        let mut next_source_refresh = tokio::time::Instant::now();
        let mut event_contention_key: Option<String> = None;
        let mut event_contention_attempt = 0u32;
        let mut deferred_symbols = std::collections::HashMap::<String, tokio::time::Instant>::new();

        let _ = self
            .set_event_source_status(
                &state.data_root,
                &user_id,
                &mode,
                &workspace_kind,
                &job_id,
                "runtime-event-queue",
                "running",
                &format!(
                    "실시간 사건 대기열 가동 (최대 {}건)",
                    super::event_runtime::MAX_RUNTIME_EVENT_QUEUE
                ),
                0,
            )
            .await;

        loop {
            let snapshot = match self
                .get_job(&user_id, &mode, &workspace_kind, &job_id)
                .await
            {
                Some(job) => job,
                None => break,
            };
            if !snapshot.config.enabled {
                break;
            }

            if tokio::time::Instant::now() >= next_source_refresh {
                match super::quote_runtime::resolve_quote_source_spec(&state, &snapshot).await {
                    Ok(Some(spec)) => {
                        let changed = quote_source
                            .as_ref()
                            .is_none_or(|source| source.signature != spec.signature);
                        if changed {
                            quote_source = Some(super::quote_runtime::QuoteSourceTask::spawn(
                                self.clone(),
                                state.clone(),
                                user_id.clone(),
                                mode.clone(),
                                workspace_kind.clone(),
                                job_id.clone(),
                                spec,
                            ));
                        }
                    }
                    Ok(None) => quote_source = None,
                    Err(error) => {
                        quote_source = None;
                        let _ = self
                            .set_event_source_status(
                                &state.data_root,
                                &user_id,
                                &mode,
                                &workspace_kind,
                                &job_id,
                                super::quote_runtime::QUOTE_SOURCE_NAME,
                                "blocked",
                                &error,
                                0,
                            )
                            .await;
                    }
                }
                match super::fill_runtime::resolve_fill_source_spec(&state, &snapshot).await {
                    Ok(Some(spec)) => {
                        let changed = fill_source
                            .as_ref()
                            .is_none_or(|source| source.signature != spec.signature);
                        if changed {
                            fill_source = Some(super::fill_runtime::FillSourceTask::spawn(
                                self.clone(),
                                state.clone(),
                                user_id.clone(),
                                mode.clone(),
                                workspace_kind.clone(),
                                job_id.clone(),
                                spec,
                            ));
                        }
                    }
                    Ok(None) => fill_source = None,
                    Err(error) => {
                        fill_source = None;
                        let provider = snapshot
                            .config
                            .execution_provider
                            .trim()
                            .to_ascii_lowercase();
                        let _ = self
                            .set_event_source_status(
                                &state.data_root,
                                &user_id,
                                &mode,
                                &workspace_kind,
                                &job_id,
                                &format!("broker-fill-{provider}"),
                                "blocked",
                                &error,
                                0,
                            )
                            .await;
                    }
                }
                next_source_refresh = tokio::time::Instant::now()
                    + std::cmp::min(
                        super::quote_runtime::source_refresh_interval(),
                        super::fill_runtime::source_refresh_interval(),
                    );
            }

            deferred_symbols.retain(|_, retry_at| *retry_at > tokio::time::Instant::now());
            let excluded = deferred_symbols.keys().cloned().collect();
            if let Some(record) = super::event_runtime::next_pending_runtime_event_except(&snapshot, &excluded) {
                if event_contention_key.as_deref() != Some(record.dedupe_key.as_str()) {
                    event_contention_key = Some(record.dedupe_key.clone());
                    event_contention_attempt = 0;
                }
                if let Err(err) = self
                    .evaluate_job_event_once(
                        state.clone(),
                        &user_id,
                        &mode,
                        &workspace_kind,
                        &job_id,
                        &record,
                    )
                    .await
                {
                    if err.starts_with("PROTECT_GAP_PENDING:") {
                        // Preserve the durable inbox and this symbol's ordering,
                        // while other symbols' fills and polling keep progressing.
                        deferred_symbols.insert(record.event.symbol.to_ascii_uppercase(),
                            tokio::time::Instant::now() + std::time::Duration::from_secs(snapshot.config.interval_seconds.max(MIN_INTERVAL_SECONDS)));
                        next_poll = tokio::time::Instant::now();
                        continue;
                    }
                    if super::workspace::is_stale_job_commit_error(&err) {
                        match event_contention_action(&record, event_contention_attempt) {
                            EventContentionAction::Retry(delay) => {
                                tokio::time::sleep(delay).await;
                                event_contention_attempt =
                                    event_contention_attempt.saturating_add(1);
                            }
                            EventContentionAction::Cooldown => {
                                // Contention is not a domain failure. Keep the
                                // durable head event pending, retain its attempts,
                                // and cool down for a normal interval. Event-time
                                // ordering remains intact within each symbol.
                                let _ = self
                                    .set_event_source_status(
                                        &state.data_root,
                                        &user_id,
                                        &mode,
                                        &workspace_kind,
                                        &job_id,
                                        "runtime-event-contention",
                                        "degraded",
                                        "동시 저장이 계속 겹쳐 실시간 사건을 순서대로 보존하고 다음 주기에 다시 처리합니다.",
                                        event_contention_attempt as u64,
                                    )
                                    .await;
                                let interval =
                                    snapshot.config.interval_seconds.max(MIN_INTERVAL_SECONDS);
                                tokio::time::sleep(std::time::Duration::from_secs(interval)).await;
                                event_contention_attempt = 0;
                            }
                        }
                        continue;
                    }
                    event_contention_key = None;
                    event_contention_attempt = 0;
                    let _ = self
                        .record_runtime_event_failure(
                            &state.data_root,
                            &user_id,
                            &mode,
                            &workspace_kind,
                            &job_id,
                            &record.dedupe_key,
                            &err,
                        )
                        .await;
                    let backoff = 1u64 << record.attempts.min(5);
                    tokio::time::sleep(std::time::Duration::from_secs(backoff.min(30))).await;
                } else {
                    event_contention_key = None;
                    event_contention_attempt = 0;
                }
                continue;
            }
            event_contention_key = None;
            event_contention_attempt = 0;

            if let Some(event) = event_queue.pop() {
                if let Err(err) = self
                    .accept_job_runtime_event(
                        &state.data_root,
                        &user_id,
                        &mode,
                        &workspace_kind,
                        &job_id,
                        event,
                    )
                    .await
                {
                    if super::workspace::is_stale_job_commit_error(&err) {
                        next_poll = tokio::time::Instant::now();
                    } else {
                        let _ = self
                            .record_job_error(
                                &state.data_root,
                                &user_id,
                                &mode,
                                &workspace_kind,
                                &job_id,
                                &err,
                            )
                            .await;
                    }
                }
                continue;
            }

            if tokio::time::Instant::now() >= next_poll {
                next_poll = self
                    .run_poll_cycle(
                        state.clone(),
                        &user_id,
                        &mode,
                        &workspace_kind,
                        &job_id,
                        snapshot.config.interval_seconds,
                    )
                    .await;
                continue;
            }

            tokio::select! {
                _ = tokio::time::sleep_until(next_poll) => {}
                event = event_rx.recv() => {
                    let Some(event) = event else {
                        break;
                    };
                    if let Err(err) = event_queue.push(event) {
                        let _ = self.record_job_error(
                            &state.data_root,
                            &user_id,
                            &mode,
                            &workspace_kind,
                            &job_id,
                            &err,
                        ).await;
                    }
                    while !event_queue.is_full() {
                        let Ok(event) = event_rx.try_recv() else {
                            break;
                        };
                        if let Err(err) = event_queue.push(event) {
                            let _ = self.record_job_error(
                                &state.data_root,
                                &user_id,
                                &mode,
                                &workspace_kind,
                                &job_id,
                                &err,
                            ).await;
                        }
                    }
                    let saturations = ingress.saturations.load(Ordering::Relaxed);
                    let coalesced = event_queue.coalesced_quotes();
                    let report_saturation = saturations > reported_saturations;
                    let report_coalescing = coalesced.saturating_sub(reported_coalesced) >= 64;
                    if report_saturation || report_coalescing {
                        let _ = self.set_event_source_status(
                            &state.data_root,
                            &user_id,
                            &mode,
                            &workspace_kind,
                            &job_id,
                            "runtime-event-queue",
                            "running",
                            &format!(
                                "실시간 사건 대기 {}/{}건 · 시세 병합 {}건 · 대기열 포화 {}회",
                                event_queue.len(),
                                super::event_runtime::MAX_RUNTIME_EVENT_QUEUE,
                                coalesced,
                                saturations,
                            ),
                            0,
                        ).await;
                        reported_saturations = saturations;
                        reported_coalesced = coalesced;
                    }
                }
            }
        }

        self.event_senders.lock().await.remove(&task_key);
        self.minute_history.lock().await.retain(|(key, _), _| key != &task_key);
        self.tasks.lock().await.remove(&task_key);
    }

    // This is also the benchmark entry: same checkpoint/retry/scheduling path.
    pub(super) async fn run_poll_cycle(
        &self,
        state: Arc<EngineState>,
        user_id: &str,
        mode: &str,
        workspace_kind: &str,
        job_id: &str,
        interval_seconds: u64,
    ) -> tokio::time::Instant {
        let mut next_poll = tokio::time::Instant::now();
        self.measure_logical(runtime_key(user_id, mode, workspace_kind, job_id), async {
            let mut success = true;
            let saved = self
                .checkpoint_job_phase(
                    &state.data_root,
                    user_id,
                    mode,
                    workspace_kind,
                    job_id,
                    "cycle_start",
                    "새 감시 사이클을 시작합니다.",
                    Some("running"),
                )
                .await;
            success &= saved.is_ok();

            let mut contention_attempt = 0u32;
            let mut contention_exhausted = false;
            loop {
                match self
                    .evaluate_job_once(state.clone(), user_id, mode, workspace_kind, job_id)
                    .await
                {
                    Ok(()) => break,
                    Err(err) if super::workspace::is_stale_job_commit_error(&err) => {
                        if contention_attempt >= MAX_EVALUATION_CONTENTION_RETRIES {
                            contention_exhausted = true;
                            success = false;
                            break;
                        }
                        tokio::time::sleep(contention_backoff(contention_attempt)).await;
                        contention_attempt = contention_attempt.saturating_add(1);
                    }
                    Err(err) => {
                        success = false;
                        let saved = self
                            .record_job_error(
                                &state.data_root,
                                user_id,
                                mode,
                                workspace_kind,
                                job_id,
                                &err,
                            )
                            .await;
                        success &= saved.is_ok();
                        break;
                    }
                }
            }

            let delay = next_evaluation_delay(interval_seconds, contention_exhausted);
            let (contention_status, contention_message, contention_retries) =
                evaluation_contention_telemetry(contention_exhausted, contention_attempt);
            let saved = self
                .set_event_source_status(
                    &state.data_root,
                    user_id,
                    mode,
                    workspace_kind,
                    job_id,
                    "evaluation-contention",
                    contention_status,
                    contention_message,
                    contention_retries,
                )
                .await;
            success &= saved.is_ok();
            next_poll = tokio::time::Instant::now() + delay;
            let next_run_at = (Utc::now()
                + chrono::Duration::from_std(delay)
                    .unwrap_or_else(|_| chrono::Duration::seconds(MIN_INTERVAL_SECONDS as i64)))
            .to_rfc3339();
            let saved = self
                .set_next_run_at(
                    &state.data_root,
                    user_id,
                    mode,
                    workspace_kind,
                    job_id,
                    &next_run_at,
                )
                .await;
            success &= saved.is_ok();
            success
        })
        .await;
        next_poll
    }

    /// Called by broker/feed supervisors owned by this job loop. The channel is
    /// only an in-memory ingress; the consumer persists and fsyncs before graph
    /// evaluation, so a process crash leaves an accepted record to replay.
    pub(super) async fn publish_runtime_event(
        &self,
        user_id: &str,
        mode: &str,
        workspace_kind: &str,
        job_id: &str,
        event: WatchBotRuntimeEventEnvelope,
    ) -> Result<(), String> {
        super::event_runtime::validate_runtime_event(&event)?;
        let key = runtime_key(user_id, mode, workspace_kind, job_id);
        let ingress = self
            .event_senders
            .lock()
            .await
            .get(&key)
            .cloned()
            .ok_or_else(|| "작업이 실행 중이 아니어서 실시간 사건을 받을 수 없습니다".to_string())?;
        if ingress.sender.capacity() == 0 {
            ingress.saturations.fetch_add(1, Ordering::Relaxed);
        }
        ingress
            .sender
            .send(event)
            .await
            .map_err(|_| "작업이 멈춰 실시간 사건을 받을 수 없습니다".to_string())
    }

    pub(super) async fn accept_job_runtime_event(
        &self,
        data_root: &str,
        user_id: &str,
        mode: &str,
        workspace_kind: &str,
        job_id: &str,
        event: WatchBotRuntimeEventEnvelope,
    ) -> Result<(), String> {
        let key = workspace_key(user_id, mode, workspace_kind);
        let snapshot =
            {
                let guard = self.inner.lock().await;
                guard.workspaces.get(&key).cloned().ok_or_else(|| {
                    "작업 저장소를 찾을 수 없습니다".to_string()
                })?
            };
        let _commit = acquire_workspace_commit(data_root, &snapshot).await;
        let (durable_snapshot, mut candidate) = {
            let mut guard = self.inner.lock().await;
            let workspace =
                available_workspace_mut(&mut guard, &key, user_id, mode, workspace_kind)?;
            let durable_snapshot = workspace.clone();
            let mut candidate = durable_snapshot.clone();
            let job = candidate
                .jobs
                .iter_mut()
                .find(|job| job.config.id == job_id)
                .ok_or_else(|| "작업을 찾을 수 없습니다".to_string())?;
            let accepted = super::event_runtime::accept_runtime_event(job, event)?;
            if accepted != super::event_runtime::RuntimeEventAccept::Accepted {
                return Ok(());
            }
            set_runtime_checkpoint(
                &mut job.runtime,
                "event_accepted",
                "실시간 사건을 저장했습니다.",
            );
            touch_workspace_job(&mut candidate, job_id)?;
            candidate.updated_at = now_rfc3339();
            (durable_snapshot, candidate)
        };

        // Prepare the comparison bytes outside the manager lock. The final
        // lightweight token closes the clone/serialize/re-lock interval without
        // putting JSON serialization back under the mutex.
        let durable_snapshot_value =
            serde_json::to_value(&durable_snapshot).map_err(|error| error.to_string())?;
        let manager = self.clone();
        let data_root = data_root.to_string();
        let user_id = user_id.to_string();
        let mode = mode.to_string();
        let workspace_kind = workspace_kind.to_string();
        let _metrics_stage = super::cycle_metrics::enter(super::cycle_metrics::Stage::Persistence);
        let publication = tokio::spawn(async move {
            // Keep the per-workspace commit guard in this detached task. Once
            // durable save starts, caller cancellation may detach the join but
            // cannot cancel publication of the exact saved candidate.
            let _commit = _commit;
            let save_root = data_root.clone();
            let saved = tokio::task::spawn_blocking(move || {
                save_workspace_file_or_restore_locked(
                    &save_root,
                    &mut candidate,
                    durable_snapshot,
                )?;
                Ok::<_, String>(candidate)
            })
            .await
            .map_err(|error| {
                tracing::warn!(%error, "workspace durable commit task failed");
                "작업 저장 실패".to_string()
            })??;
            let candidate = saved;

            #[cfg(test)]
            let publish_hook = manager
                .runtime_event_publish_test_hook
                .lock()
                .unwrap_or_else(|error| error.into_inner())
                .clone();
            #[cfg(test)]
            if let Some(hook) = &publish_hook {
                hook.saved.notify_one();
                hook.release.notified().await;
            }

            let publication_result: Result<(), String> = async {
                let current_snapshot = {
                    let guard = manager.inner.lock().await;
                    guard.workspaces.get(&key).cloned().ok_or_else(|| {
                        format!(
                            "workspace not found while publishing: {user_id}/{mode}/{workspace_kind}"
                        )
                    })?
                };
                let publication_token = (
                    current_snapshot.job_revision_clock,
                    current_snapshot.updated_at.clone(),
                    current_snapshot
                        .persistence_head
                        .as_ref()
                        .map(|head| (head.typed_sha256.clone(), head.chain_sha256.clone())),
                );
                if serde_json::to_value(&current_snapshot).map_err(|error| error.to_string())?
                    != durable_snapshot_value
                {
                    return Err("workspace changed while publishing durable runtime event".to_string());
                }
                let mut guard = manager.inner.lock().await;
                let workspace =
                    available_workspace_mut(&mut guard, &key, &user_id, &mode, &workspace_kind)?;
                let current_token = (
                    workspace.job_revision_clock,
                    workspace.updated_at.clone(),
                    workspace
                        .persistence_head
                        .as_ref()
                        .map(|head| (head.typed_sha256.clone(), head.chain_sha256.clone())),
                );
                if current_token != publication_token {
                    return Err(
                        "workspace changed after publish comparison; durable replay required"
                            .to_string(),
                    );
                }
                *workspace = candidate;
                Ok(())
            }.await;
            let result = if let Err(publication_error) = publication_result {
                // No other local durable writer can pass the commit guard.
                // Reconcile immediately, before admitting the next save, rather
                // than leaving a stale typed precondition until process restart.
                let identity = empty_workspace(&user_id, &mode, &workspace_kind);
                let replay = tokio::task::spawn_blocking(move || {
                    super::persistence::replay_workspace_after_publication_failure(
                        &data_root, &identity,
                    )
                })
                .await;
                let mut guard = manager.inner.lock().await;
                match replay {
                    Ok(Ok(recovered)) => {
                        tracing::warn!(%publication_error, "workspace publication reconciled from durable head");
                        guard.workspaces.insert(key.clone(), recovered);
                        Err("작업 상태 저장이 겹쳐 저장된 상태로 되돌렸습니다".to_string())
                    }
                    failure => {
                        tracing::warn!(?failure, %publication_error, "workspace publication recovery failed");
                        let reason = "작업 상태 복구 실패".to_string();
                        guard
                            .unavailable_workspaces
                            .insert(key.clone(), reason.clone());
                        Err(reason)
                    }
                }
            } else {
                Ok(())
            };
            #[cfg(test)]
            if let Some(hook) = publish_hook {
                hook.completed.notify_one();
            }
            result
        });
        publication
            .await
            .map_err(|error| {
                tracing::warn!(%error, "workspace publication task failed");
                "작업 저장 실패".to_string()
            })?
    }

    async fn record_runtime_event_failure(
        &self,
        data_root: &str,
        user_id: &str,
        mode: &str,
        workspace_kind: &str,
        job_id: &str,
        dedupe_key: &str,
        error: &str,
    ) -> Result<(), String> {
        let key = workspace_key(user_id, mode, workspace_kind);
        let mut guard = self.inner.lock().await;
        let workspace = available_workspace_mut(&mut guard, &key, user_id, mode, workspace_kind)?;
        let durable_snapshot = workspace.clone();
        let job = workspace
            .jobs
            .iter_mut()
            .find(|job| job.config.id == job_id)
            .ok_or_else(|| "작업을 찾을 수 없습니다".to_string())?;
        super::event_runtime::mark_runtime_event_failed(job, dedupe_key, error)?;
        job.runtime.last_error = Some(error.to_string());
        set_runtime_checkpoint(
            &mut job.runtime,
            "event_retry",
            format!("실시간 사건 평가를 재시도합니다: {error}"),
        );
        touch_workspace_job(workspace, job_id)?;
        workspace.updated_at = now_rfc3339();
        save_workspace_file_or_restore(data_root, workspace, durable_snapshot)
    }

    pub(super) async fn persist_job_update(
        &self,
        data_root: &str,
        user_id: &str,
        mode: &str,
        workspace_kind: &str,
        expected_revision: u64,
        execution_account: &str,
        mut updated: WatchBotPersistedJob,
    ) -> Result<u64, String> {
        let execution_scope =
            (!updated.config.dry_run).then(|| super::ownership::OwnershipExecutionScope {
                job_id: updated.config.id.clone(),
                provider: updated.config.execution_provider.clone(),
                profile: updated.config.execution_profile.clone(),
                account: execution_account.to_string(),
                currency: super::ownership::job_currency(&updated),
            });
        if !updated.config.dry_run {
            let money = resolve_job_money(&updated.config.stocks)?;
            super::ownership::ensure_job_ownership(&mut updated, data_root, money);
            super::ownership::reconcile_job_ownership(&mut updated, money);
            super::ownership::sync_job_runtime(&mut updated, data_root);
            super::ownership::compact_fill_history(&mut updated);
        } else {
            super::ownership::compact_fill_history(&mut updated);
        }
        for row in &mut updated.stocks {
            let date = if row.daily_buys.date.is_empty() {
                super::portfolio_risk::market_date_key(Utc::now().timestamp(), resolve_job_money(&updated.config.stocks)?)
            } else { row.daily_buys.date.clone() };
            super::protect_ledger::sync_slots(row, &updated.fills, &date);
            super::protect_ledger::settle(row, &updated.fills);
        }
        super::ownership::sync_job_runtime(&mut updated, data_root);
        super::fingerprint::finish_halted(&mut updated);
        restore_authored_stocks(&mut updated.authored_stocks, &mut updated.config.stocks);
        let key = workspace_key(user_id, mode, workspace_kind);
        let mut guard = self.inner.lock().await;
        let workspace = available_workspace_mut(&mut guard, &key, user_id, mode, workspace_kind)?;
        let durable_snapshot = workspace.clone();
        let revision =
            replace_workspace_job_if_revision_matches(workspace, expected_revision, updated)?;
        if let Some(scope) = execution_scope {
            // Commit arbitration first preserves a same/newer durable scope
            // tuple. The semantic reducer then evaluates the final position
            // against the live resolved account before the single fsync.
            super::ownership::apply_workspace_execution_scope_diagnostics(workspace, &[scope]);
        }
        workspace.updated_at = now_rfc3339();
        save_workspace_file_or_restore(data_root, workspace, durable_snapshot)?;
        Ok(revision)
    }

    /// Publish newly observed first-trade facts under the same manager lock and
    /// durable CAS that owns the epoch. Evaluation snapshots cannot write these
    /// fields through the ordinary whole-job replacement path.
    pub(super) async fn accept_observation_facts(
        &self,
        scope: ObservationScope<'_>,
        expected_revision: u64,
        facts: &mut HashMap<
            String,
            crate::c1_preparation::requirements::Checked<crate::c1_preparation::feed::FirstTrade>,
        >,
    ) -> Result<Option<(u64, WatchBotPersistedJob)>, String> {
        let key = workspace_key(scope.user_id, scope.mode, scope.workspace_kind);
        let mut guard = self.inner.lock().await;
        let workspace = available_workspace_mut(
            &mut guard,
            &key,
            scope.user_id,
            scope.mode,
            scope.workspace_kind,
        )?;
        let index = workspace
            .jobs
            .iter()
            .position(|job| job.config.id == scope.job_id)
            .ok_or_else(|| "작업을 찾을 수 없습니다".to_string())?;
        let current_revision = workspace.jobs[index].runtime.state_revision;
        if current_revision != expected_revision {
            tracing::debug!(job_id = %scope.job_id, expected_revision, current_revision, "stale watch-job commit");
            return Err(super::workspace::STALE_JOB_COMMIT_PREFIX.to_string());
        }
        let durable_snapshot = workspace.clone();
        if !super::observation::accept_first_trades(&mut workspace.jobs[index], facts) {
            return Ok(None);
        }
        let revision = touch_workspace_job(workspace, scope.job_id)?;
        workspace.updated_at = now_rfc3339();
        save_workspace_file_or_restore(scope.data_root, workspace, durable_snapshot)?;
        let published = workspace
            .jobs
            .iter()
            .find(|job| job.config.id == scope.job_id)
            .cloned()
            .ok_or_else(|| "작업을 찾을 수 없습니다".to_string())?;
        Ok(Some((revision, published)))
    }

    pub(super) async fn persist_broker_stop_transition(
        &self,
        scope: &super::gateway::StopGateway<'_>,
        workspace_kind: &str,
        expected_revision: u64,
        updated: WatchBotPersistedJob,
    ) -> Result<u64, String> {
        self.persist_job_update(
            &scope.state.data_root, scope.user_id, scope.mode, workspace_kind,
            expected_revision, scope.account, updated,
        ).await
    }

    /// B7/F5 durability boundary: this fsynced workspace write must complete
    /// before the caller performs any external order submit.
    #[allow(clippy::too_many_arguments)]
    pub(super) async fn persist_live_order_intent(
        &self,
        data_root: &str,
        user_id: &str,
        mode: &str,
        workspace_kind: &str,
        job_id: &str,
        expected_revision: u64,
        intent: &WatchBotFill,
        row: &WatchBotStockRuntime,
    ) -> Result<u64, String> {
        let key = workspace_key(user_id, mode, workspace_kind);
        let mut guard = self.inner.lock().await;
        let workspace = available_workspace_mut(&mut guard, &key, user_id, mode, workspace_kind)?;
        let durable_snapshot = workspace.clone();
        let job = workspace
            .jobs
            .iter_mut()
            .find(|job| job.config.id == job_id)
            .ok_or_else(|| "작업을 찾을 수 없습니다".to_string())?;
        if job.runtime.state_revision != expected_revision {
            tracing::debug!(%job_id, expected_revision, current_revision = job.runtime.state_revision, "stale watch-job commit");
            return Err(super::workspace::STALE_JOB_COMMIT_PREFIX.to_string());
        }
        let intent_id = intent
            .client_intent_id
            .as_deref()
            .ok_or_else(|| "주문 식별번호가 없어 주문을 보내지 않았습니다".to_string())?;
        if job
            .fills
            .iter()
            .any(|fill| fill.client_intent_id.as_deref() == Some(intent_id))
        {
            return Err("같은 주문이 이미 저장되어 있어 다시 보내지 않았습니다".to_string());
        }
        let money = resolve_job_money(&job.config.stocks)?;
        super::ownership::ensure_job_ownership(job, data_root, money);
        super::protect_ledger::copy_runtime_projection(job, row);
        job.fills.insert(0, intent.clone());
        let today = super::portfolio_risk::market_date_key(Utc::now().timestamp(), money);
        for row in &mut job.stocks { super::protect_ledger::sync_slots(row, &job.fills, &today); }
        super::ownership::sync_job_runtime(job, data_root);
        super::ownership::compact_fill_history(job);
        set_runtime_checkpoint(
            &mut job.runtime,
            "order_intent_persisted",
            "주문을 증권사 전송 전에 저장했습니다.",
        );
        let revision = touch_workspace_job(workspace, job_id)?;
        workspace.updated_at = now_rfc3339();
        save_workspace_file_or_restore(data_root, workspace, durable_snapshot)?;
        Ok(revision)
    }

    #[allow(clippy::too_many_arguments)]
    pub(super) async fn bind_persisted_live_order_intent(
        &self,
        data_root: &str,
        user_id: &str,
        mode: &str,
        workspace_kind: &str,
        job_id: &str,
        expected_revision: u64,
        intent_id: &str,
        broker_order_id: &str,
        broker_org_no: Option<&str>,
        broker_venue: Option<&str>,
        broker_ord_dvsn: Option<&str>,
        // 미장 원주문의 (세션, 거래소). 바인드와 같은 디스크 기록에 넣어 크래시에도 남긴다.
        us_route: Option<(&str, &str)>,
    ) -> Result<u64, String> {
        let key = workspace_key(user_id, mode, workspace_kind);
        let mut guard = self.inner.lock().await;
        let workspace = available_workspace_mut(&mut guard, &key, user_id, mode, workspace_kind)?;
        let durable_snapshot = workspace.clone();
        let job = workspace
            .jobs
            .iter_mut()
            .find(|job| job.config.id == job_id)
            .ok_or_else(|| "작업을 찾을 수 없습니다".to_string())?;
        let current_revision = job.runtime.state_revision;
        bind_live_order_intent(&mut job.fills, intent_id, broker_order_id)?;
        if let Some(fill) = job
            .fills
            .iter_mut()
            .find(|fill| fill.client_intent_id.as_deref() == Some(intent_id))
        {
            fill.broker_org_no = broker_org_no
                .map(str::trim)
                .filter(|value| !value.is_empty())
                .map(str::to_string);
            if let Some(venue) = broker_venue
                .map(str::trim)
                .filter(|venue| matches!(*venue, "KRX" | "NXT" | "SOR"))
            {
                fill.venue = Some(venue.to_string());
            }
            if let Some(dvsn) = broker_ord_dvsn.map(str::trim).filter(|dvsn| !dvsn.is_empty()) {
                fill.broker_ord_dvsn = Some(dvsn.to_string());
            }
            if let Some((session, venue)) = us_route {
                fill.order_session = Some(session.to_string());
                fill.venue = Some(venue.to_string());
            }
            if let Some(signal_key) = fill.signal_key.as_deref() {
                super::approval::consume_candidate(&mut job.approval_candidates, signal_key);
            }
        }
        super::model::broker_stop::record_exit_disposition(job, intent_id, None, current_revision);
        set_runtime_checkpoint(
            &mut job.runtime,
            "broker_order_bound",
            format!("증권사 주문번호 {broker_order_id}를 기록했습니다."),
        );
        let revision = touch_workspace_job(workspace, job_id)?;
        workspace.updated_at = now_rfc3339();
        save_workspace_file_or_restore(data_root, workspace, durable_snapshot)?;
        if current_revision != expected_revision {
            tracing::debug!(%job_id, expected_revision, current_revision, "stale watch-job commit after durable broker binding");
            return Err(super::workspace::STALE_JOB_COMMIT_PREFIX.to_string());
        }
        Ok(revision)
    }

    #[allow(clippy::too_many_arguments)]
    pub(super) async fn mark_persisted_live_order_intent_unknown(
        &self,
        data_root: &str,
        user_id: &str,
        mode: &str,
        workspace_kind: &str,
        job_id: &str,
        expected_revision: u64,
        intent_id: &str,
        error: &str,
    ) -> Result<u64, String> {
        let key = workspace_key(user_id, mode, workspace_kind);
        let mut guard = self.inner.lock().await;
        let workspace = available_workspace_mut(&mut guard, &key, user_id, mode, workspace_kind)?;
        let durable_snapshot = workspace.clone();
        let job = workspace
            .jobs
            .iter_mut()
            .find(|job| job.config.id == job_id)
            .ok_or_else(|| "작업을 찾을 수 없습니다".to_string())?;
        let current_revision = job.runtime.state_revision;
        mark_live_order_intent_unknown(&mut job.fills, intent_id, error)?;
        job.runtime.last_error = Some(error.to_string());
        let outcome = super::order_outcome::error_outcome(error);
        if let Some(fill) = job.fills.iter().find(|fill| fill.client_intent_id.as_deref() == Some(intent_id)) {
            if matches!(outcome, super::order_outcome::Outcome::NotSent | super::order_outcome::Outcome::Rejected(_)) {
                for row in job.stocks.iter_mut().filter(|row| row.code.eq_ignore_ascii_case(&fill.stock_code)) {
                    row.daily_buys.reserved_ids.remove(&fill.id);
                }
            } else if let Some(signal_key) = fill.signal_key.as_deref() {
                super::approval::consume_candidate(&mut job.approval_candidates, signal_key);
            }
        }
        set_runtime_checkpoint(&mut job.runtime, super::order_outcome::status(&outcome), super::order_outcome::message(&outcome));
        super::model::broker_stop::record_exit_disposition(job, intent_id, Some(error), current_revision);
        let revision = touch_workspace_job(workspace, job_id)?;
        workspace.updated_at = now_rfc3339();
        save_workspace_file_or_restore(data_root, workspace, durable_snapshot)?;
        if current_revision != expected_revision {
            tracing::debug!(%job_id, expected_revision, current_revision, "stale watch-job commit after durable unknown-outcome mark");
            return Err(super::workspace::STALE_JOB_COMMIT_PREFIX.to_string());
        }
        Ok(revision)
    }

    async fn record_job_error(
        &self,
        data_root: &str,
        user_id: &str,
        mode: &str,
        workspace_kind: &str,
        job_id: &str,
        error: &str,
    ) -> Result<(), String> {
        let key = workspace_key(user_id, mode, workspace_kind);
        let mut guard = self.inner.lock().await;
        let workspace = available_workspace_mut(&mut guard, &key, user_id, mode, workspace_kind)?;
        let durable_snapshot = workspace.clone();
        let job = workspace
            .jobs
            .iter_mut()
            .find(|job| job.config.id == job_id)
            .ok_or_else(|| "작업을 찾을 수 없습니다".to_string())?;
        job.runtime.status = "error".to_string();
        job.runtime.last_error = Some(error.to_string());
        // A Korean cause (e.g. 「보유 종목 조회 실패」) is shown; a raw one stays in the log.
        let screen = if error.chars().any(|c| ('가'..='힣').contains(&c)) {
            format!("감시 실행 오류: {error}")
        } else {
            tracing::warn!(%job_id, %error, "watch loop error");
            "감시 실행 오류".to_string()
        };
        set_runtime_checkpoint(&mut job.runtime, "loop_error", screen.clone());
        push_event(
            &mut job.events,
            new_event(
                "system",
                "error",
                None,
                None,
                screen,
                job.config.dry_run,
                None,
            ).alert("system_error"),
        );
        touch_workspace_job(workspace, job_id)?;
        workspace.updated_at = now_rfc3339();
        save_workspace_file_or_restore(data_root, workspace, durable_snapshot)
    }

    async fn checkpoint_job_phase(
        &self,
        data_root: &str,
        user_id: &str,
        mode: &str,
        workspace_kind: &str,
        job_id: &str,
        phase: &str,
        message: &str,
        status: Option<&str>,
    ) -> Result<(), String> {
        let key = workspace_key(user_id, mode, workspace_kind);
        let mut guard = self.inner.lock().await;
        let workspace = available_workspace_mut(&mut guard, &key, user_id, mode, workspace_kind)?;
        let durable_snapshot = workspace.clone();
        let job = workspace
            .jobs
            .iter_mut()
            .find(|job| job.config.id == job_id)
            .ok_or_else(|| "작업을 찾을 수 없습니다".to_string())?;
        if let Some(status) = status {
            job.runtime.status = status.to_string();
        }
        set_runtime_checkpoint(&mut job.runtime, phase, message);
        touch_workspace_job(workspace, job_id)?;
        workspace.updated_at = now_rfc3339();
        save_workspace_file_or_restore(data_root, workspace, durable_snapshot)
    }

    async fn set_next_run_at(
        &self,
        data_root: &str,
        user_id: &str,
        mode: &str,
        workspace_kind: &str,
        job_id: &str,
        next_run_at: &str,
    ) -> Result<(), String> {
        let key = workspace_key(user_id, mode, workspace_kind);
        let mut guard = self.inner.lock().await;
        let workspace = available_workspace_mut(&mut guard, &key, user_id, mode, workspace_kind)?;
        let durable_snapshot = workspace.clone();
        let job = workspace
            .jobs
            .iter_mut()
            .find(|job| job.config.id == job_id)
            .ok_or_else(|| "작업을 찾을 수 없습니다".to_string())?;
        if let Some(metrics) =
            self.last_cycle_metrics(&runtime_key(user_id, mode, workspace_kind, job_id))
        {
            job.runtime.last_cycle_metrics = Some(metrics);
        }
        job.runtime.next_run_at = Some(next_run_at.to_string());
        set_runtime_checkpoint(
            &mut job.runtime,
            "sleep_scheduled",
            format!("다음 실행이 {next_run_at} 로 예약되었습니다."),
        );
        touch_workspace_job(workspace, job_id)?;
        workspace.updated_at = now_rfc3339();
        save_workspace_file_or_restore(data_root, workspace, durable_snapshot)
    }
}

/// 저장 직전, **펼친 목록을 사용자가 적은 원본으로 되돌린다.**
///
/// 사이클은 유니버스 티커(`@KOSPI` 등)를 펼친 결과로 `config.stocks` 를 갈아끼워
/// 평가한다. 그 상태 그대로 저장하면 `@KOSPI` 가 사라지고 그 순간의 스크리너
/// 후보만 굳어, 다음 사이클부터 유니버스가 더 이상 갱신되지 않는다(실측
/// 2026-08-18: `@KOSPI` 를 고른 잡의 저장본이 고정 46종이었고 그중 34종이
/// KOSDAQ 이었다). 저장 지점이 여러 곳이라 호출부마다 되돌리면 하나 빠뜨리기
/// 쉬우므로, 디스크로 나가는 유일한 길목에서 한 번에 되돌린다.
pub(super) fn restore_authored_stocks(
    authored: &mut Option<Vec<WatchBotStock>>,
    stocks: &mut Vec<WatchBotStock>,
) {
    if let Some(original) = authored.take() {
        *stocks = original;
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    const PUBLICATION_RACE_DEADLOCK_TIMEOUT: std::time::Duration = std::time::Duration::from_secs(60);
    use crate::candle::Candle;
    use crate::graph_runtime::interpreter::{
        evaluate_graph_plan_for_event_with_session_context,
        evaluate_graph_plan_with_session_context,
    };
    use crate::graph_runtime::model::build_plan_from_builder_state;
    use crate::strategy::Action;
    use chrono::TimeZone;

    fn minimal_job(job_id: &str) -> WatchBotPersistedJob {
        serde_json::from_value(serde_json::json!({
            "currency": "KRW",
            "money_scale": 1,
            "config": {
                "id": job_id,
                "name": "intent durability",
                "strategy_name": "strategy",
                "dry_run": false,
                "execution_provider": "kis",
                "execution_profile": "prod"
            }
        }))
        .expect("minimal persisted job")
    }

    fn stock(code: &str) -> WatchBotStock {
        WatchBotStock {
            code: code.to_string(),
            name: code.to_string(),
            exchange: String::new(),
            exchange_name: String::new(),
            position_limit_amount: None,
            position_limit_ratio_pct: None,
        }
    }

    #[tokio::test(flavor = "multi_thread", worker_threads = 2)]
    async fn runtime_event_persistence_does_not_hold_manager_lock_during_delta_fsync() {
        let test_temp = crate::test_temp::TestTempDir::new("mytradingdesk-event-lock");
        let root = test_temp.path().to_path_buf();
        let root_text = root.to_str().unwrap().to_string();
        let user_id = "event-lock-user";
        let mode = "prod";
        let kind = WATCH_BOT_WORKSPACE_KIND_DRY_RUN;
        let job_id = "event-lock-job";
        let mut workspace = empty_workspace(user_id, mode, kind);
        let mut job = minimal_job(job_id);
        job.config.dry_run = true;
        workspace.jobs.push(job);
        save_workspace_file(&root_text, &workspace).unwrap();

        let manager = WatchBotManager::default();
        manager
            .inner
            .lock()
            .await
            .workspaces
            .insert(workspace_key(user_id, mode, kind), workspace.clone());
        let workspace_path =
            super::super::persistence::workspace_file_path(&root_text, user_id, mode, kind);
        let fsync = Arc::new(super::super::persistence::WorkspaceFsyncTestControl::default());
        super::super::persistence::set_workspace_fsync_test_hook(
            workspace_path.clone(),
            Some(fsync.clone()),
        );
        let event = WatchBotRuntimeEventEnvelope {
            kind: "quote_tick".to_string(),
            provider: "ls".to_string(),
            market: "kr".to_string(),
            session: Some("J".to_string()),
            symbol: "005930".to_string(),
            event_at: "2026-09-21T00:00:00Z".to_string(),
            received_at: "2026-09-21T00:00:00.001Z".to_string(),
            source: "fixture".to_string(),
            ..WatchBotRuntimeEventEnvelope::default()
        };
        let task_manager = manager.clone();
        let task_root = root_text.clone();
        let task = tokio::spawn(async move {
            task_manager
                .accept_job_runtime_event(&task_root, user_id, mode, kind, job_id, event)
                .await
        });
        fsync.entered.notified().await;

        let started = std::time::Instant::now();
        let manager_guard =
            tokio::time::timeout(std::time::Duration::from_millis(100), manager.inner.lock())
                .await
                .expect("manager lock must remain available while durable commit waits");
        let wait = started.elapsed();
        drop(manager_guard);
        println!(
            "W-R04-b manager_lock_wait_at_pre_fsync_gate_us={}",
            wait.as_micros()
        );

        fsync.release();
        super::super::persistence::set_workspace_fsync_test_hook(workspace_path, None);
        task.await.unwrap().unwrap();
        let persisted = load_all_workspaces(&root_text);
        assert_eq!(persisted.workspaces[0].jobs[0].runtime_events.len(), 1);
        let persisted_event = &persisted.workspaces[0].jobs[0].runtime_events[0].event;
        assert_eq!(persisted_event.event_at, "2026-09-21T00:00:00Z");
        assert_eq!(persisted_event.received_at, "2026-09-21T00:00:00.001Z");
    }

    #[tokio::test(flavor = "multi_thread", worker_threads = 2)]
    async fn runtime_event_abort_after_save_still_publishes_and_next_save_succeeds() {
        let test_temp = crate::test_temp::TestTempDir::new("mytradingdesk-event-abort");
        let root = test_temp.path().to_path_buf();
        let root_text = root.to_str().unwrap().to_string();
        let user_id = "event-abort-user";
        let mode = "prod";
        let kind = WATCH_BOT_WORKSPACE_KIND_DRY_RUN;
        let job_id = "event-abort-job";
        let mut workspace = empty_workspace(user_id, mode, kind);
        let mut job = minimal_job(job_id);
        job.config.dry_run = true;
        workspace.jobs.push(job);
        save_workspace_file(&root_text, &workspace).unwrap();

        let manager = WatchBotManager::default();
        manager
            .inner
            .lock()
            .await
            .workspaces
            .insert(workspace_key(user_id, mode, kind), workspace);
        let hook = RuntimeEventPublishTestHook {
            saved: Arc::new(tokio::sync::Notify::new()),
            release: Arc::new(tokio::sync::Notify::new()),
            completed: Arc::new(tokio::sync::Notify::new()),
        };
        *manager
            .runtime_event_publish_test_hook
            .lock()
            .unwrap_or_else(|error| error.into_inner()) = Some(hook.clone());

        let first = WatchBotRuntimeEventEnvelope {
            kind: "quote_tick".to_string(),
            provider: "ls".to_string(),
            market: "kr".to_string(),
            session: Some("J".to_string()),
            symbol: "005930".to_string(),
            event_at: "2026-09-21T00:00:00Z".to_string(),
            received_at: "2026-09-21T00:00:00.001Z".to_string(),
            source: "abort-fixture".to_string(),
            ..WatchBotRuntimeEventEnvelope::default()
        };
        let task_manager = manager.clone();
        let task_root = root_text.clone();
        let task = tokio::spawn(async move {
            task_manager
                .accept_job_runtime_event(&task_root, user_id, mode, kind, job_id, first)
                .await
        });
        hook.saved.notified().await;
        task.abort();
        assert!(task.await.unwrap_err().is_cancelled());
        hook.release.notify_one();
        hook.completed.notified().await;
        *manager
            .runtime_event_publish_test_hook
            .lock()
            .unwrap_or_else(|error| error.into_inner()) = None;

        let memory_after_abort = manager
            .inner
            .lock()
            .await
            .workspaces
            .get(&workspace_key(user_id, mode, kind))
            .cloned()
            .unwrap();
        let disk_after_abort = load_all_workspaces(&root_text);
        assert!(disk_after_abort.unavailable_workspaces.is_empty());
        assert_eq!(memory_after_abort.jobs[0].runtime_events.len(), 1);
        assert_eq!(
            disk_after_abort.workspaces[0].jobs[0].runtime_events.len(),
            1
        );
        assert_eq!(
            serde_json::to_value(&memory_after_abort).unwrap(),
            serde_json::to_value(&disk_after_abort.workspaces[0]).unwrap()
        );

        let second = WatchBotRuntimeEventEnvelope {
            kind: "quote_tick".to_string(),
            provider: "ls".to_string(),
            market: "kr".to_string(),
            session: Some("J".to_string()),
            symbol: "000660".to_string(),
            event_at: "2026-09-21T00:00:01Z".to_string(),
            received_at: "2026-09-21T00:00:01.001Z".to_string(),
            source: "next-save-fixture".to_string(),
            ..WatchBotRuntimeEventEnvelope::default()
        };
        manager
            .accept_job_runtime_event(&root_text, user_id, mode, kind, job_id, second)
            .await
            .unwrap();
        let memory_final = manager
            .inner
            .lock()
            .await
            .workspaces
            .get(&workspace_key(user_id, mode, kind))
            .cloned()
            .unwrap();
        let disk_final = load_all_workspaces(&root_text);
        assert!(disk_final.unavailable_workspaces.is_empty());
        assert_eq!(memory_final.jobs[0].runtime_events.len(), 2);
        assert_eq!(
            serde_json::to_value(&memory_final).unwrap(),
            serde_json::to_value(&disk_final.workspaces[0]).unwrap()
        );
    }

    // All cases stop at the actual save-complete / publication-pending boundary.
    // The stop case registers the real caller in tasks so the API aborts it.
    async fn publication_race_case(case: &str) {
        let test_temp = crate::test_temp::TestTempDir::new("mytradingdesk-w-r04-c");
        let root = test_temp.path().to_path_buf();
        let root_text = root.to_str().unwrap().to_string();
        let user = "publication-race-user";
        let mode = "prod";
        let kind = WATCH_BOT_WORKSPACE_KIND_DRY_RUN;
        let job_id = "publication-race-job";
        let key = workspace_key(user, mode, kind);
        let task_key = runtime_key(user, mode, kind, job_id);
        let mut workspace = empty_workspace(user, mode, kind);
        let mut job = minimal_job(job_id);
        job.config.dry_run = true;
        job.config.enabled = true;
        workspace.jobs.push(job);
        save_workspace_file(&root_text, &workspace).unwrap();
        let manager = WatchBotManager::default();
        manager
            .inner
            .lock()
            .await
            .workspaces
            .insert(key.clone(), workspace);
        let hook = RuntimeEventPublishTestHook {
            saved: Arc::new(tokio::sync::Notify::new()),
            release: Arc::new(tokio::sync::Notify::new()),
            completed: Arc::new(tokio::sync::Notify::new()),
        };
        *manager.runtime_event_publish_test_hook.lock().unwrap() = Some(hook.clone());
        let event = WatchBotRuntimeEventEnvelope {
            kind: "quote_tick".to_string(),
            provider: "ls".to_string(),
            market: "kr".to_string(),
            session: Some("J".to_string()),
            symbol: "005930".to_string(),
            event_at: "2026-09-21T00:00:00Z".to_string(),
            received_at: "2026-09-21T00:00:00.001Z".to_string(),
            source: "publication-race-fixture".to_string(),
            ..WatchBotRuntimeEventEnvelope::default()
        };
        let task_manager = manager.clone();
        let task_root = root_text.clone();
        let (result_tx, result_rx) = tokio::sync::oneshot::channel();
        let task = tokio::spawn(async move {
            let result = task_manager
                .accept_job_runtime_event(&task_root, user, mode, kind, job_id, event)
                .await;
            let _ = result_tx.send(result);
        });
        let abort_handle = task.abort_handle();
        manager.tasks.lock().await.insert(task_key.clone(), task);
        tokio::time::timeout(PUBLICATION_RACE_DEADLOCK_TIMEOUT, hook.saved.notified())
            .await
            .unwrap();

        let mut stop = None;
        match case {
            "stop" => {
                let stop_manager = manager.clone();
                let stop_root = root_text.clone();
                let mut pending = tokio::spawn(async move {
                    stop_manager
                        .stop_job_task_first(&stop_root, user, mode, kind, job_id)
                        .await
                });
                tokio::time::timeout(PUBLICATION_RACE_DEADLOCK_TIMEOUT, async {
                    while !abort_handle.is_finished() {
                        tokio::task::yield_now().await;
                    }
                })
                .await
                .unwrap();
                assert!(has_emergency_stop_intent(&root_text, &task_key).unwrap());
                assert!(
                    tokio::time::timeout(std::time::Duration::from_millis(30), &mut pending)
                        .await
                        .is_err(),
                    "stop must wait for publication, not fail with busy"
                );
                // A waiting stop must leave the manager mutex free for publication.
                let guard =
                    tokio::time::timeout(std::time::Duration::from_secs(1), manager.inner.lock())
                        .await
                        .unwrap();
                assert!(!guard.unavailable_workspaces.contains_key(&key));
                drop(guard);
                stop = Some(pending);
            }
            "ordinary" => {
                let error = manager
                    .set_next_run_at(&root_text, user, mode, kind, job_id, "2026-09-21T00:01:00Z")
                    .await
                    .unwrap_err();
                assert!(error.contains("다른 저장이 진행 중"));
                assert!(!manager
                    .inner
                    .lock()
                    .await
                    .unavailable_workspaces
                    .contains_key(&key));
            }
            "changed" | "corrupt" | "replay-save" => {
                manager
                    .inner
                    .lock()
                    .await
                    .workspaces
                    .get_mut(&key)
                    .unwrap()
                    .updated_at = "uncommitted-change".into();
                if case == "corrupt" {
                    let path = super::super::persistence::workspace_file_path(
                        &root_text, user, mode, kind,
                    );
                    std::fs::write(path, b"invalid durable JSON").unwrap();
                }
            }
            "unavailable" => {
                manager
                    .inner
                    .lock()
                    .await
                    .unavailable_workspaces
                    .insert(key.clone(), "permanent fixture gate".into());
            }
            _ => unreachable!(),
        }
        // Release the blocking worker even if an assertion fails.
        struct ReplayGate(
            std::path::PathBuf,
            Arc<super::super::persistence::WorkspaceFsyncTestControl>,
        );
        impl Drop for ReplayGate {
            fn drop(&mut self) {
                super::super::persistence::workspace_replay_test_hook()
                    .lock()
                    .unwrap_or_else(|error| error.into_inner())
                    .remove(&self.0);
                self.1.release();
            }
        }
        let replay_gate = (case == "replay-save").then(|| {
            let control = Arc::new(super::super::persistence::WorkspaceFsyncTestControl::default());
            let path = super::super::persistence::workspace_file_path(&root_text, user, mode, kind);
            super::super::persistence::workspace_replay_test_hook()
                .lock()
                .unwrap_or_else(|error| error.into_inner())
                .insert(path.clone(), control.clone());
            ReplayGate(path, control)
        });
        *manager.runtime_event_publish_test_hook.lock().unwrap() = None;
        hook.release.notify_one();
        if let Some(gate) = replay_gate {
            tokio::time::timeout(PUBLICATION_RACE_DEADLOCK_TIMEOUT, gate.1.entered.notified())
                .await
                .unwrap();
            let before = manager.inner.lock().await.workspaces[&key].clone();
            assert_eq!(before.updated_at, "uncommitted-change");
            let error = manager
                .set_next_run_at(&root_text, user, mode, kind, job_id, "2026-09-21T00:01:00Z")
                .await
                .unwrap_err();
            assert!(
                error.contains("다른 저장이 진행 중"),
                "save must be fenced during replay: {error}"
            );
            let guard = manager.inner.lock().await;
            assert!(!guard.unavailable_workspaces.contains_key(&key));
            assert_eq!(
                serde_json::to_value(&guard.workspaces[&key]).unwrap(),
                serde_json::to_value(&before).unwrap()
            );
            drop(guard);
            drop(gate);
        }
        tokio::time::timeout(PUBLICATION_RACE_DEADLOCK_TIMEOUT, hook.completed.notified())
            .await
            .unwrap();
        if let Some(stop) = stop {
            let stopped = tokio::time::timeout(PUBLICATION_RACE_DEADLOCK_TIMEOUT, stop)
                .await
                .unwrap()
                .unwrap()
                .unwrap();
            assert!(!stopped.config.enabled);
            assert!(!has_emergency_stop_intent(&root_text, &task_key).unwrap());
            assert!(
                result_rx.await.is_err(),
                "actual caller was aborted by stop API"
            );
        } else {
            let result = result_rx.await.unwrap();
            if case == "ordinary" {
                result.unwrap();
            } else if case == "corrupt" {
                assert!(result.unwrap_err().contains("작업 상태 복구 실패"));
            } else {
                assert!(result.unwrap_err().contains("저장된 상태로 되돌렸습니다"));
            }
        }
        let memory = manager.inner.lock().await.workspaces[&key].clone();
        if case == "corrupt" {
            assert!(
                manager.inner.lock().await.unavailable_workspaces[&key].contains("작업 상태 복구 실패")
            );
            assert!(manager
                .set_next_run_at(&root_text, user, mode, kind, job_id, "2026-09-21T00:02:00Z")
                .await
                .unwrap_err()
                .contains("작업 저장소를 사용할 수 없습니다"));
        } else {
            let recovered = super::super::persistence::replay_workspace_after_publication_failure(
                &root_text, &memory,
            )
            .unwrap();
            assert_eq!(
                serde_json::to_value(&memory).unwrap(),
                serde_json::to_value(&recovered).unwrap()
            );
            assert_eq!(
                memory.persistence_head.as_ref().unwrap().chain_sha256,
                recovered.persistence_head.as_ref().unwrap().chain_sha256
            );
            assert_eq!(memory.jobs[0].runtime_events.len(), 1);
            if case == "unavailable" {
                assert_eq!(
                    manager.inner.lock().await.unavailable_workspaces[&key],
                    "permanent fixture gate"
                );
            } else {
                assert!(!manager
                    .inner
                    .lock()
                    .await
                    .unavailable_workspaces
                    .contains_key(&key));
                manager
                    .set_next_run_at(&root_text, user, mode, kind, job_id, "2026-09-21T00:02:00Z")
                    .await
                    .unwrap();
                let final_memory = manager.inner.lock().await.workspaces[&key].clone();
                let final_disk =
                    super::super::persistence::replay_workspace_after_publication_failure(
                        &root_text,
                        &final_memory,
                    )
                    .unwrap();
                assert_eq!(
                    serde_json::to_value(final_memory).unwrap(),
                    serde_json::to_value(final_disk).unwrap()
                );
            }
        }
        if let Some(task) = manager.tasks.lock().await.remove(&task_key) {
            task.await.unwrap();
        }
        std::fs::remove_dir_all(root).unwrap();
    }

    #[tokio::test(flavor = "multi_thread", worker_threads = 2)]
    async fn publication_race_real_stop_waits_and_next_save_succeeds() {
        publication_race_case("stop").await;
    }

    #[tokio::test(flavor = "multi_thread", worker_threads = 2)]
    async fn publication_race_ordinary_save_retries_without_unavailable() {
        publication_race_case("ordinary").await;
    }

    #[tokio::test(flavor = "multi_thread", worker_threads = 2)]
    async fn publication_race_changed_memory_replays_before_next_save() {
        publication_race_case("changed").await;
    }

    #[tokio::test(flavor = "multi_thread", worker_threads = 2)]
    async fn publication_race_save_during_replay_retries_after_recovery() {
        publication_race_case("replay-save").await;
    }

    #[tokio::test(flavor = "multi_thread", worker_threads = 2)]
    async fn publication_race_unavailable_replays_but_preserves_safety_gate() {
        publication_race_case("unavailable").await;
    }

    #[tokio::test(flavor = "multi_thread", worker_threads = 2)]
    async fn publication_race_failed_replay_blocks_next_save() {
        publication_race_case("corrupt").await;
    }

    // WTS #70: a multi-delta chain must stay byte-identical through a failed
    // publication, reject a concurrent next save while replaying, and accept the
    // next save only after the durable head has replaced the stale memory copy.
    #[tokio::test(flavor = "multi_thread", worker_threads = 2)]
    async fn publication_race_multi_delta_recovery_fences_next_save_and_keeps_chain() {
        use super::super::persistence;

        let test_temp = crate::test_temp::TestTempDir::new("mytradingdesk-w-r04-multi-delta");
        let root = test_temp.path().to_path_buf();
        let root_text = root.to_str().unwrap().to_string();
        let user = "multi-delta-user";
        let mode = "prod";
        let kind = WATCH_BOT_WORKSPACE_KIND_DRY_RUN;
        let job_id = "multi-delta-job";
        let key = workspace_key(user, mode, kind);
        let identity = empty_workspace(user, mode, kind);

        let mut workspace = identity.clone();
        let mut job = minimal_job(job_id);
        job.config.dry_run = true;
        job.config.enabled = true;
        workspace.jobs.push(job);
        save_workspace_file(&root_text, &workspace).unwrap();

        // Five real durable delta appends, each changing the logical workspace
        // and advancing the byte chain through the ordinary commit path.
        let mut durable = workspace.clone();
        for revision in 1..=5u64 {
            let mut next = durable.clone();
            next.job_revision_clock = revision;
            next.updated_at = format!("accumulated-{revision}");
            next.jobs[0].runtime.total_cycles = revision;
            persistence::save_workspace_file_or_restore(&root_text, &mut next, durable.clone())
                .unwrap();
            durable = next;
        }
        let durable_chain =
            persistence::replay_workspace_after_publication_failure(&root_text, &identity).unwrap();
        let head = durable_chain.persistence_head.as_ref().unwrap();
        assert_eq!(head.delta_records, 5);
        assert_eq!(durable_chain.jobs[0].runtime.total_cycles, 5);
        assert_eq!(
            serde_json::to_value(&durable_chain).unwrap(),
            serde_json::to_value(&durable).unwrap()
        );

        let manager = WatchBotManager::default();
        manager
            .inner
            .lock()
            .await
            .workspaces
            .insert(key.clone(), durable_chain);
        let hook = RuntimeEventPublishTestHook {
            saved: Arc::new(tokio::sync::Notify::new()),
            release: Arc::new(tokio::sync::Notify::new()),
            completed: Arc::new(tokio::sync::Notify::new()),
        };
        *manager.runtime_event_publish_test_hook.lock().unwrap() = Some(hook.clone());
        let event = WatchBotRuntimeEventEnvelope {
            kind: "quote_tick".to_string(),
            provider: "ls".to_string(),
            market: "kr".to_string(),
            session: Some("J".to_string()),
            symbol: "005930".to_string(),
            event_at: "2026-09-21T00:00:00Z".to_string(),
            received_at: "2026-09-21T00:00:00.001Z".to_string(),
            source: "multi-delta-fixture".to_string(),
            ..WatchBotRuntimeEventEnvelope::default()
        };
        let task_manager = manager.clone();
        let task_root = root_text.clone();
        let task = tokio::spawn(async move {
            task_manager
                .accept_job_runtime_event(&task_root, user, mode, kind, job_id, event)
                .await
        });
        tokio::time::timeout(PUBLICATION_RACE_DEADLOCK_TIMEOUT, hook.saved.notified())
            .await
            .unwrap();
        // A different writer advanced memory after the durable save; publishing
        // this candidate must fail and reconcile the durable head instead.
        manager
            .inner
            .lock()
            .await
            .workspaces
            .get_mut(&key)
            .unwrap()
            .updated_at = "uncommitted-change".into();

        struct ReplayGate(
            std::path::PathBuf,
            Arc<persistence::WorkspaceFsyncTestControl>,
        );
        impl Drop for ReplayGate {
            fn drop(&mut self) {
                persistence::workspace_replay_test_hook()
                    .lock()
                    .unwrap_or_else(|error| error.into_inner())
                    .remove(&self.0);
                self.1.release();
            }
        }
        let control = Arc::new(persistence::WorkspaceFsyncTestControl::default());
        let path = persistence::workspace_file_path(&root_text, user, mode, kind);
        persistence::workspace_replay_test_hook()
            .lock()
            .unwrap_or_else(|error| error.into_inner())
            .insert(path.clone(), control.clone());
        let gate = ReplayGate(path, control);
        *manager.runtime_event_publish_test_hook.lock().unwrap() = None;
        hook.release.notify_one();
        tokio::time::timeout(PUBLICATION_RACE_DEADLOCK_TIMEOUT, gate.1.entered.notified())
            .await
            .unwrap();
        let stuck = manager.inner.lock().await.workspaces[&key].clone();
        assert_eq!(stuck.updated_at, "uncommitted-change");
        let error = manager
            .set_next_run_at(&root_text, user, mode, kind, job_id, "2026-09-21T00:01:00Z")
            .await
            .unwrap_err();
        assert!(
            error.contains("다른 저장이 진행 중"),
            "save must be fenced during replay: {error}"
        );
        let guard = manager.inner.lock().await;
        assert!(!guard.unavailable_workspaces.contains_key(&key));
        assert_eq!(
            serde_json::to_value(&guard.workspaces[&key]).unwrap(),
            serde_json::to_value(&stuck).unwrap()
        );
        drop(guard);
        drop(gate);
        tokio::time::timeout(PUBLICATION_RACE_DEADLOCK_TIMEOUT, hook.completed.notified())
            .await
            .unwrap();
        assert!(task
            .await
            .unwrap()
            .unwrap_err()
            .contains("저장된 상태로 되돌렸습니다"));

        let memory = manager.inner.lock().await.workspaces[&key].clone();
        let disk =
            persistence::replay_workspace_after_publication_failure(&root_text, &identity).unwrap();
        assert_eq!(
            serde_json::to_value(&memory).unwrap(),
            serde_json::to_value(&disk).unwrap()
        );
        let disk_head = disk.persistence_head.as_ref().unwrap();
        let memory_head = memory.persistence_head.as_ref().unwrap();
        assert_eq!(disk_head.chain_sha256, memory_head.chain_sha256);
        assert_eq!(disk_head.raw_sha256, memory_head.raw_sha256);
        assert_eq!(disk_head.delta_records, 6);
        assert!(disk_head.delta_records >= 5);
        assert_eq!(disk.jobs[0].runtime.total_cycles, 5);
        assert_eq!(disk.jobs[0].runtime_events.len(), 1);

        manager
            .set_next_run_at(&root_text, user, mode, kind, job_id, "2026-09-21T00:02:00Z")
            .await
            .unwrap();
        let saved_memory = manager.inner.lock().await.workspaces[&key].clone();
        let saved_disk =
            persistence::replay_workspace_after_publication_failure(&root_text, &identity).unwrap();
        assert_eq!(
            serde_json::to_value(&saved_memory).unwrap(),
            serde_json::to_value(&saved_disk).unwrap()
        );
        assert_eq!(
            saved_disk.persistence_head.as_ref().unwrap().chain_sha256,
            saved_memory.persistence_head.as_ref().unwrap().chain_sha256
        );
        assert_eq!(saved_disk.persistence_head.as_ref().unwrap().delta_records, 7);
        assert_eq!(saved_disk.jobs[0].runtime.total_cycles, 5);
        assert_eq!(saved_disk.jobs[0].runtime_events.len(), 1);
        assert_eq!(
            saved_disk.jobs[0].runtime.next_run_at.as_deref(),
            Some("2026-09-21T00:02:00Z")
        );
        assert!(!manager
            .inner
            .lock()
            .await
            .unavailable_workspaces
            .contains_key(&key));
    }

    #[tokio::test]
    async fn c1_actual_manager_anchor_commit_is_durable_and_stale_safe() {
        let test_temp = crate::test_temp::TestTempDir::new("mytradingdesk-c1-manager");
        let root = test_temp.path().to_path_buf();
        let root_text = root.to_str().unwrap().to_string();
        let user_id = "c1-manager-user";
        let mode = "prod";
        let kind = WATCH_BOT_WORKSPACE_KIND_DRY_RUN;
        let job_id = "c1-manager-job";
        let mut job = minimal_job(job_id);
        job.config.dry_run = true;
        job.config.enabled = true;
        super::super::observation::bootstrap_legacy(&mut job, 1_000).unwrap();
        job.runtime.state_revision = 1;
        let mut workspace = empty_workspace(user_id, mode, kind);
        workspace.job_revision_clock = 1;
        workspace.jobs.push(job);
        save_workspace_file(&root_text, &workspace).unwrap();

        let manager = WatchBotManager::default();
        manager
            .inner
            .lock()
            .await
            .workspaces
            .insert(workspace_key(user_id, mode, kind), workspace);
        let identity = crate::c1_preparation::observation::SourceIdentity {
            market: "kospi".into(),
            listing_exchange: "KOSPI".into(),
            symbol: "005930".into(),
            venue: "J".into(),
            tr: "S3_".into(),
            source_period: "1m".into(),
            label: "interval_start.v1".into(),
            price: "trade".into(),
        };
        let mut facts = HashMap::from([(
            "005930".into(),
            Ok(crate::c1_preparation::feed::FirstTrade {
                identity,
                received_ns: 1_500_000_001,
                generation: "generation-1".into(),
            }),
        )]);
        let (revision, published) = manager
            .accept_observation_facts(
                ObservationScope {
                    data_root: &root_text,
                    user_id,
                    mode,
                    workspace_kind: kind,
                    job_id,
                },
                1,
                &mut facts,
            )
            .await
            .unwrap()
            .unwrap();
        assert!(revision > 1);
        assert_eq!(
            published
                .runtime
                .observation_anchors
                .as_ref()
                .unwrap()
                .0
                .len(),
            1
        );
        let reloaded = load_all_workspaces(&root_text);
        assert_eq!(
            reloaded.workspaces[0].jobs[0]
                .runtime
                .observation_anchors
                .as_ref()
                .unwrap()
                .0
                .len(),
            1
        );
        assert!(manager
            .accept_observation_facts(
                ObservationScope {
                    data_root: &root_text,
                    user_id,
                    mode,
                    workspace_kind: kind,
                    job_id,
                },
                1,
                &mut facts,
            )
            .await
            .is_err());
    }

    fn six_entrypoint_builder_state() -> serde_json::Value {
        let definitions = [
            (
                "on_bar",
                "bar_close",
                "z_bar_action",
                "periodic-bar-close",
                "buy",
            ),
            (
                "on_open",
                "session_open",
                "a_open_action",
                "periodic-session-open",
                "buy",
            ),
            (
                "on_close",
                "session_close",
                "b_close_action",
                "periodic-session-close",
                "buy",
            ),
            (
                "on_quote",
                "quote_tick",
                "event_quote_action",
                "event-quote-tick",
                "buy",
            ),
            (
                "on_fill",
                "order_fill",
                "event_fill_action",
                "event-order-fill",
                "sell",
            ),
            (
                "on_flat",
                "position_closed",
                "event_flat_action",
                "event-position-closed",
                "buy",
            ),
        ];
        let entrypoints = definitions
			.iter()
			.map(|(trigger_id, trigger, _, _, _)| {
				serde_json::json!({"id": trigger_id, "trigger": trigger})
			})
			.collect::<Vec<_>>();
        let nodes = definitions
            .iter()
            .flat_map(|(trigger_id, trigger, action_id, title, action)| {
                [
                    serde_json::json!({
                        "id": trigger_id, "kind": "trigger", "title": trigger,
                        "data": {"trigger": trigger}
                    }),
                    serde_json::json!({
                        "id": action_id, "kind": "action", "title": title,
                        "data": {"action": action}
                    }),
                ]
            })
            .collect::<Vec<_>>();
        let edges = definitions
			.iter()
			.map(|(trigger_id, _, action_id, _, _)| {
				serde_json::json!({"source": trigger_id, "target": action_id})
			})
			.collect::<Vec<_>>();
        serde_json::json!({
            "algorithm": {"graph": {
                "entryTrigger": "bar_close",
                "entrypoints": entrypoints,
                "nodes": nodes,
                "edges": edges
            }}
        })
    }

    fn kst_bar(hour: u32, minute: u32) -> Candle {
        let kst = chrono::FixedOffset::east_opt(9 * 3600).expect("KST offset");
        let ts = kst
            .with_ymd_and_hms(2026, 9, 3, hour, minute, 0)
            .single()
            .expect("valid KST bar")
            .timestamp();
        Candle::new(ts, 100.0, 101.0, 99.0, 100.0, 10.0)
    }

    fn j_session_context(
        evaluation_at: i64,
    ) -> crate::session_evaluation::SessionEvaluationContext {
        let definition = crate::session_evaluation::SessionContracts::load()
            .unwrap()
            .session("J")
            .unwrap()
            .clone();
        let trading_date = definition.trading_date(evaluation_at).unwrap();
        crate::session_evaluation::SessionEvaluationContext::injected(
            definition,
            trading_date,
            crate::session_evaluation::SessionCalendarState::KnownOpen { axes: vec![] },
            evaluation_at,
            kst_bar(8, 0).ts,
            Some(crate::session_evaluation::BoundaryEvidence {
                axis: "krx".to_string(),
                completed_at: evaluation_at,
                available_at: evaluation_at,
                source: "fixture_1m".to_string(),
            }),
        )
        .scoped("fixture-job", "005930")
    }

    fn assert_signal(
        signal: crate::graph_runtime::interpreter::RuntimeGraphSignal,
        action: Action,
        title: &str,
    ) {
        assert_eq!(
            std::mem::discriminant(&signal.action),
            std::mem::discriminant(&action),
            "{}",
            signal.reason
        );
        assert!(signal.reason.contains(title), "{}", signal.reason);
    }

    #[tokio::test]
    async fn one_plan_registers_timer_quote_fill_and_dispatches_all_six_entrypoints() {
        let builder_state = six_entrypoint_builder_state();
        let plan =
            build_plan_from_builder_state(&builder_state, &std::collections::BTreeMap::new())
                .expect("six-entrypoint builder graph is valid")
                .expect("graph plan");
        let triggers = plan
            .entrypoints
            .iter()
            .map(|entrypoint| entrypoint.trigger.as_str())
            .collect::<std::collections::BTreeSet<_>>();
        assert_eq!(
            triggers,
            std::collections::BTreeSet::from([
                "bar_close",
                "order_fill",
                "position_closed",
                "quote_tick",
                "session_close",
                "session_open",
            ])
        );

        let row = WatchBotStockRuntime::default();
        for (candles, title) in [
            (vec![kst_bar(10, 0), kst_bar(10, 5)], "periodic-bar-close"),
            (vec![kst_bar(8, 55), kst_bar(9, 0)], "periodic-session-open"),
            (
                vec![kst_bar(15, 25), kst_bar(15, 30)],
                "periodic-session-close",
            ),
        ] {
            let context = j_session_context(candles.last().unwrap().ts);
            assert_signal(
                evaluate_graph_plan_with_session_context(
                    &plan,
                    &row,
                    &candles,
                    None,
                    &std::collections::BTreeMap::new(),
                    &context,
                    false,
                )
                .expect("periodic dispatch"),
                Action::Buy,
                title,
            );
        }

        let quote = WatchBotRuntimeEventEnvelope {
            kind: "quote_tick".to_string(),
            provider: "ls".to_string(),
            market: "kr".to_string(),
            session: Some("UN".to_string()),
            symbol: "005930".to_string(),
            event_at: "2026-09-03T10:05:00+09:00".to_string(),
            received_at: "2026-09-03T10:05:01+09:00".to_string(),
            source: "ls-redis-sse".to_string(),
            ..WatchBotRuntimeEventEnvelope::default()
        };
        let mut fill = WatchBotRuntimeEventEnvelope {
            kind: "order_fill".to_string(),
            provider: "toss".to_string(),
            profile: "prod".to_string(),
            market: "kr".to_string(),
            symbol: "005930".to_string(),
            order_id: Some("order-1".to_string()),
            fill_id: Some("fill-1".to_string()),
            side: Some("SELL".to_string()),
            fill_qty: Some(3),
            fill_price: Some(72_500.0),
            event_at: "2026-09-03T10:05:00+09:00".to_string(),
            received_at: "2026-09-03T10:05:01+09:00".to_string(),
            source: "toss-order-history".to_string(),
            ..WatchBotRuntimeEventEnvelope::default()
        };
        for (event, action, title) in [
            (&quote, Action::Buy, "event-quote-tick"),
            (&fill, Action::Sell, "event-order-fill"),
        ] {
            super::super::event_runtime::validate_runtime_event(event).expect("valid live event");
            let context = j_session_context(kst_bar(10, 5).ts);
            assert_signal(
                evaluate_graph_plan_for_event_with_session_context(
                    &plan,
                    &row,
                    &[kst_bar(10, 5)],
                    None,
                    &std::collections::BTreeMap::new(),
                    &super::super::event_runtime::to_graph_event(event),
                    &context,
                    false,
                )
                .expect("exact live-event dispatch"),
                action,
                title,
            );
        }
        let closed = super::super::event_runtime::derive_position_closed_event(&fill, 3, 0)
            .expect("valid fill transition")
            .expect("positive-to-zero derives position_closed");
        let context = j_session_context(kst_bar(10, 5).ts);
        assert_signal(
            evaluate_graph_plan_for_event_with_session_context(
                &plan,
                &row,
                &[kst_bar(10, 5)],
                None,
                &std::collections::BTreeMap::new(),
                &super::super::event_runtime::to_graph_event(&closed),
                &context,
                false,
            )
            .expect("derived close dispatch"),
            Action::Buy,
            "event-position-closed",
        );
        fill.fill_qty = Some(2);
        assert!(
            super::super::event_runtime::derive_position_closed_event(&fill, 3, 1)
                .expect("partial sell transition")
                .is_none()
        );

        let app = axum::Router::new().route(
            "/api/execution/providers",
            axum::routing::get(|| async {
                axum::Json(serde_json::json!({
                    "providers": [{"provider": "toss", "fill_kind": "reconciled"}]
                }))
            }),
        );
        let listener = tokio::net::TcpListener::bind("127.0.0.1:0")
            .await
            .expect("bind fixture gateway");
        let address = listener.local_addr().expect("fixture gateway address");
        let server = tokio::spawn(async move {
            axum::serve(listener, app)
                .await
                .expect("fixture gateway server");
        });
        let mut state = EngineState::default();
        state.gateway_internal_url = format!("http://{address}");
        let mut job: WatchBotPersistedJob = serde_json::from_value(serde_json::json!({
            "currency": "KRW",
            "money_scale": 1,
            "config": {
                "id": "six-entrypoints",
                "name": "six entrypoints",
                "strategy_name": "six entrypoints",
                "builder_state": builder_state,
                "stocks": [{"code": "005930"}],
                "signal_timeframe": "1m",
                "interval_seconds": 300,
                "dry_run": false,
                "enabled": true,
                "execution_provider": "toss",
                "execution_profile": "prod",
                "market_session": "UN"
            }
        }))
        .expect("persisted six-entrypoint job");
        job.config.enabled = true;
        assert_eq!(
            next_evaluation_delay(job.config.interval_seconds, false).as_secs(),
            300
        );
        assert_eq!(
            super::super::quote_runtime::source_refresh_interval().as_secs(),
            30
        );
        assert_eq!(
            super::super::fill_runtime::source_refresh_interval().as_secs(),
            30
        );
        let quote_spec = super::super::quote_runtime::resolve_quote_source_spec(&state, &job)
            .await
            .expect("quote source resolution")
            .expect("quote_tick registers quote source");
        assert_eq!(quote_spec.codes, vec!["005930"]);
        assert_eq!(quote_spec.session, "UN");
        super::super::fill_runtime::validate_fill_entrypoint_startability(&state, &job)
            .expect("periodic entrypoints make fill subscription startable");
        assert!(
            super::super::fill_runtime::resolve_fill_source_spec(&state, &job)
                .await
                .expect("fill source resolution")
                .is_some()
        );
        server.abort();
    }

    #[tokio::test]
    async fn bounded_ingress_backpressures_without_losing_fifo_events() {
        let (sender, mut receiver) = tokio::sync::mpsc::channel::<u8>(2);
        sender.send(1).await.unwrap();
        sender.send(2).await.unwrap();
        assert_eq!(receiver.len(), 2);
        assert_eq!(sender.capacity(), 0);

        let blocked_sender = sender.clone();
        let blocked = tokio::spawn(async move { blocked_sender.send(3).await });
        tokio::task::yield_now().await;
        assert!(
            !blocked.is_finished(),
            "a full ingress must apply backpressure"
        );

        assert_eq!(receiver.recv().await, Some(1));
        blocked.await.unwrap().unwrap();
        assert_eq!(receiver.len(), 2);
        assert_eq!(receiver.recv().await, Some(2));
        assert_eq!(receiver.recv().await, Some(3));
    }

    #[test]
    fn event_contention_budget_is_bounded_without_mutating_the_durable_head() {
        let head = WatchBotRuntimeEventRecord {
            dedupe_key: "head-event".to_string(),
            status: "accepted".to_string(),
            attempts: 2,
            last_error: Some("prior-domain-failure".to_string()),
            ..WatchBotRuntimeEventRecord::default()
        };
        let before = head.clone();

        for attempt in 0..MAX_EVENT_CONTENTION_RETRIES {
            let EventContentionAction::Retry(delay) = event_contention_action(&head, attempt)
            else {
                panic!("contention retry budget ended early at {attempt}");
            };
            assert!(delay >= std::time::Duration::from_millis(10));
            assert!(delay <= std::time::Duration::from_millis(250));
        }
        assert_eq!(
            event_contention_action(&head, MAX_EVENT_CONTENTION_RETRIES),
            EventContentionAction::Cooldown
        );
        assert_eq!(
            head, before,
            "CAS contention must not consume domain attempts"
        );
    }

    #[test]
    fn exhausted_evaluation_contention_returns_to_the_configured_interval() {
        let normal = next_evaluation_delay(300, false);
        let contention = next_evaluation_delay(300, true);

        assert_eq!(normal, std::time::Duration::from_secs(300));
        assert_eq!(contention, normal);
        assert_eq!(
            next_evaluation_delay(1, true),
            std::time::Duration::from_secs(MIN_INTERVAL_SECONDS)
        );
        let (status, message, retries) = evaluation_contention_telemetry(true, 4);
        assert_eq!(status, "degraded");
        assert!(message.contains("다음 주기"));
        assert_eq!(retries, 4);
        assert_ne!(status, "error");
    }

    /// **회귀 고정: 유효 목록(소유권 복구로 늘어난 목록)이 저장본에 굳으면 안 된다.**
    ///
    /// 평가는 명시 목록 밖의 작업 소유 포지션을 유효 대상에 복구하지만, 저장본에는
    /// 사용자가 적은 목록만 남아야 한다.
    #[test]
    fn saving_keeps_the_authored_list_not_the_recovered_effective_list() {
        let mut authored = Some(vec![stock("005930")]);
        let mut stocks = vec![stock("005930"), stock("000660")];

        restore_authored_stocks(&mut authored, &mut stocks);

        assert_eq!(
            stocks.iter().map(|s| s.code.as_str()).collect::<Vec<_>>(),
            vec!["005930"],
            "저장본에는 사용자가 적은 목록이 남아야 한다"
        );
        assert!(authored.is_none(), "복원 뒤에는 비워 둔다");
    }

    /// 복구가 없던 잡은 그대로 저장된다(원본 보관 자체가 없다).
    #[test]
    fn saving_leaves_a_plain_stock_list_untouched() {
        let mut authored: Option<Vec<WatchBotStock>> = None;
        let mut stocks = vec![stock("005930")];

        restore_authored_stocks(&mut authored, &mut stocks);

        assert_eq!(
            stocks.iter().map(|s| s.code.as_str()).collect::<Vec<_>>(),
            vec!["005930"]
        );
    }

    #[test]
    fn stale_whole_job_commit_cannot_overwrite_equal_diagnostic_revision() {
        let mut workspace =
            empty_workspace("cas-user", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER);
        let mut original = minimal_job("cas-job");
        let mut position = WatchBotOwnedPosition::default();
        position.diagnostic.revision = 0;
        original
            .ownership
            .positions
            .insert("005930".to_string(), position);
        let base_revision = upsert_workspace_job(&mut workspace, original);
        let mut stale = workspace.jobs[0].clone();

        let mut concurrent = workspace.jobs[0].clone();
        {
            let diagnostic = &mut concurrent
                .ownership
                .positions
                .get_mut("005930")
                .unwrap()
                .diagnostic;
            diagnostic.revision = 1;
            diagnostic.message = "poller-wins".to_string();
        }
        let current_revision = upsert_workspace_job(&mut workspace, concurrent);

        {
            let diagnostic = &mut stale
                .ownership
                .positions
                .get_mut("005930")
                .unwrap()
                .diagnostic;
            diagnostic.revision = 1;
            diagnostic.message = "stale-evaluation".to_string();
        }
        let error = replace_workspace_job_if_revision_matches(&mut workspace, base_revision, stale)
            .unwrap_err();

        assert!(super::super::workspace::is_stale_job_commit_error(&error));
        assert_eq!(workspace.jobs[0].runtime.state_revision, current_revision);
        assert_eq!(
            workspace.jobs[0].ownership.positions["005930"]
                .diagnostic
                .message,
            "poller-wins"
        );
    }

    #[test]
    fn equal_revision_commit_merges_current_telemetry_and_diagnostic_axes() {
        let mut workspace =
            empty_workspace("cas-user", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER);
        let mut original = minimal_job("merge-job");
        original
            .ownership
            .positions
            .insert("005930".to_string(), WatchBotOwnedPosition::default());
        let base_revision = upsert_workspace_job(&mut workspace, original);
        let mut evaluation = workspace.jobs[0].clone();
        evaluation.runtime.status = "evaluation-result".to_string();

        let current = &mut workspace.jobs[0];
        let source = current
            .runtime
            .event_sources
            .entry("quote".to_string())
            .or_default();
        source.status = "running".to_string();
        source.message = "fresh telemetry".to_string();
        let diagnostic = &mut current
            .ownership
            .positions
            .get_mut("005930")
            .unwrap()
            .diagnostic;
        diagnostic.scope_status = "scope_mismatch".to_string();
        diagnostic.scope_kind = "execution_scope_mismatch".to_string();
        diagnostic.scope_revision = 3;
        diagnostic.mismatch_status = "confirmed".to_string();
        diagnostic.mismatch_revision = 4;
        diagnostic.observation_id = Some("fresh-poll".to_string());

        replace_workspace_job_if_revision_matches(&mut workspace, base_revision, evaluation)
            .unwrap();
        let committed = &workspace.jobs[0];
        assert_eq!(committed.runtime.status, "evaluation-result");
        assert_eq!(
            committed.runtime.event_sources["quote"].message,
            "fresh telemetry"
        );
        let diagnostic = &committed.ownership.positions["005930"].diagnostic;
        assert_eq!(diagnostic.scope_status, "scope_mismatch");
        assert_eq!(diagnostic.scope_revision, 3);
        assert_eq!(diagnostic.mismatch_status, "confirmed");
        assert_eq!(diagnostic.mismatch_revision, 4);
        assert_eq!(diagnostic.observation_id.as_deref(), Some("fresh-poll"));
    }

    #[test]
    fn equal_revision_commit_keeps_a_newer_fill_scope_axis() {
        let mut workspace =
            empty_workspace("cas-user", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER);
        let mut original = minimal_job("fill-scope-merge");
        original
            .ownership
            .positions
            .insert("005930".to_string(), WatchBotOwnedPosition::default());
        let base_revision = upsert_workspace_job(&mut workspace, original);
        let mut evaluation = workspace.jobs[0].clone();
        let position = evaluation.ownership.positions.get_mut("005930").unwrap();
        position.accounting.strategy_qty = Some(1);
        position.diagnostic.scope_status = "scope_mismatch".to_string();
        position.diagnostic.scope_kind = "execution_scope_mismatch".to_string();
        position.diagnostic.scope_severity = "high".to_string();
        position.diagnostic.scope_message = "new fill scope".to_string();
        position.diagnostic.scope_revision = 1;
        position.diagnostic.job_owned_quantity = 1;

        replace_workspace_job_if_revision_matches(&mut workspace, base_revision, evaluation)
            .unwrap();
        let diagnostic = &workspace.jobs[0].ownership.positions["005930"].diagnostic;
        assert_eq!(diagnostic.scope_status, "scope_mismatch");
        assert_eq!(diagnostic.scope_kind, "execution_scope_mismatch");
        assert_eq!(diagnostic.scope_revision, 1);
        assert_eq!(diagnostic.job_owned_quantity, 1);
    }

    #[test]
    fn commit_reducer_corrects_a_newer_self_account_scope_result() {
        let mut workspace =
            empty_workspace("cas-user", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER);
        let mut original = minimal_job("scope-r-plus-one");
        original.ownership.schema_version = super::super::ownership::OWNERSHIP_SCHEMA_VERSION;
        original.ownership.status = super::super::ownership::OWNERSHIP_READY.to_string();
        let mut position = WatchBotOwnedPosition::default();
        position.provider = "kis".to_string();
        position.profile = "prod".to_string();
        position.account = "12345678".to_string();
        position.provenance_source = "fill".to_string();
        position.accounting.strategy_qty = Some(1);
        position.diagnostic.scope_status = "scope_mismatch".to_string();
        position.diagnostic.scope_kind = "execution_scope_mismatch".to_string();
        position.diagnostic.scope_severity = "high".to_string();
        position.diagnostic.scope_message = "durable account mismatch".to_string();
        position.diagnostic.scope_revision = 7;
        position.diagnostic.job_owned_quantity = 1;
        original
            .ownership
            .positions
            .insert("005930".to_string(), position);
        let base_revision = upsert_workspace_job(&mut workspace, original);

        // This is the exact old failure shape: a fill clone self-compared its
        // account and produced an authoritative tuple at R+1.
        let mut evaluation = workspace.jobs[0].clone();
        let diagnostic = &mut evaluation
            .ownership
            .positions
            .get_mut("005930")
            .unwrap()
            .diagnostic;
        diagnostic.scope_status = "authoritative".to_string();
        diagnostic.scope_kind.clear();
        diagnostic.scope_severity.clear();
        diagnostic.scope_message.clear();
        diagnostic.scope_revision = 8;
        replace_workspace_job_if_revision_matches(&mut workspace, base_revision, evaluation)
            .unwrap();

        let changed = super::super::ownership::apply_workspace_execution_scope_diagnostics(
            &mut workspace,
            &[super::super::ownership::OwnershipExecutionScope {
                job_id: "scope-r-plus-one".to_string(),
                provider: "kis".to_string(),
                profile: "prod".to_string(),
                account: "87654321".to_string(),
                currency: "KRW".to_string(),
            }],
        );
        assert!(changed.contains("scope-r-plus-one"));
        let diagnostic = &workspace.jobs[0].ownership.positions["005930"].diagnostic;
        assert_eq!(diagnostic.scope_status, "scope_mismatch");
        assert_eq!(diagnostic.scope_kind, "execution_scope_mismatch");
        assert_eq!(diagnostic.scope_severity, "high");
        assert!(!diagnostic.scope_message.is_empty());
        assert_eq!(diagnostic.scope_revision, 9);
    }

    #[test]
    fn stale_whole_job_commit_preserves_concurrent_config_position_and_events() {
        let mut workspace =
            empty_workspace("cas-user", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER);
        let base_revision = upsert_workspace_job(&mut workspace, minimal_job("cas-job"));
        let mut stale = workspace.jobs[0].clone();
        stale.events.push(new_event(
            "cycle",
            "info",
            None,
            None,
            "stale cycle".to_string(),
            false,
            None,
        ));

        let mut concurrent = workspace.jobs[0].clone();
        concurrent.config.execution_profile = "paper".to_string();
        concurrent.events.push(new_event(
            "operator",
            "warning",
            None,
            None,
            "operator change".to_string(),
            false,
            None,
        ));
        concurrent
            .ownership
            .positions
            .insert("005930".to_string(), WatchBotOwnedPosition::default());
        upsert_workspace_job(&mut workspace, concurrent);

        assert!(
            replace_workspace_job_if_revision_matches(&mut workspace, base_revision, stale,)
                .is_err()
        );
        assert_eq!(workspace.jobs[0].config.execution_profile, "paper");
        assert!(workspace.jobs[0].ownership.positions.contains_key("005930"));
        assert!(workspace.jobs[0]
            .events
            .iter()
            .any(|event| event.message == "operator change"));
        assert!(!workspace.jobs[0]
            .events
            .iter()
            .any(|event| event.message == "stale cycle"));
    }

    #[test]
    fn deleted_or_recreated_job_rejects_an_inflight_snapshot() {
        let mut workspace =
            empty_workspace("cas-user", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER);
        let base_revision = upsert_workspace_job(&mut workspace, minimal_job("cas-job"));
        let stale = workspace.jobs[0].clone();
        delete_job_from_workspace(&mut workspace, "cas-job").unwrap();

        assert!(replace_workspace_job_if_revision_matches(
            &mut workspace,
            base_revision,
            stale.clone(),
        )
        .is_err());

        let recreated_revision = upsert_workspace_job(&mut workspace, minimal_job("cas-job"));
        assert!(recreated_revision > base_revision);
        assert!(
            replace_workspace_job_if_revision_matches(&mut workspace, base_revision, stale,)
                .is_err()
        );
    }

    #[tokio::test]
    async fn protected_delete_rejection_leaves_runtime_task_and_job_state_untouched() {
        let manager = WatchBotManager::default();
        let user_id = "delete-gate-user";
        let mode = "prod";
        let workspace_kind = WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER;
        let job_id = "protected-job";
        let mut job = minimal_job(job_id);
        job.config.enabled = true;
        job.runtime.status = "running".to_string();
        job.ownership.schema_version = super::super::ownership::OWNERSHIP_SCHEMA_VERSION;
        job.ownership.status = super::super::ownership::OWNERSHIP_READY.to_string();
        let mut position = WatchBotOwnedPosition::default();
        position.accounting.strategy_qty = Some(1);
        position.provider = "kis".to_string();
        position.profile = "prod".to_string();
        position.account = "12345678".to_string();
        position.provenance_source = super::super::ownership::PROVENANCE_FILL.to_string();
        position.diagnostic.scope_status = "authoritative".to_string();
        job.ownership
            .positions
            .insert("005930".to_string(), position);
        let mut workspace = empty_workspace(user_id, mode, workspace_kind);
        workspace.jobs.push(job);
        manager
            .inner
            .lock()
            .await
            .workspaces
            .insert(workspace_key(user_id, mode, workspace_kind), workspace);
        let task_key = runtime_key(user_id, mode, workspace_kind, job_id);
        manager.tasks.lock().await.insert(
            task_key.clone(),
            tokio::spawn(async { std::future::pending::<()>().await }),
        );
        let state = Arc::new(EngineState::default());

        assert!(manager
            .delete_job(state, user_id, mode, workspace_kind, job_id)
            .await
            .is_err());
        assert!(manager.tasks.lock().await.contains_key(&task_key));
        let saved = manager
            .inner
            .lock()
            .await
            .workspaces
            .get(&workspace_key(user_id, mode, workspace_kind))
            .unwrap()
            .jobs[0]
            .clone();
        assert!(saved.config.enabled);
        assert_eq!(saved.runtime.status, "running");
        if let Some(handle) = manager.tasks.lock().await.remove(&task_key) {
            handle.abort();
        };
    }

    #[test]
    fn delete_final_gate_rechecks_ownership_acquired_after_phase_one() {
        let mut workspace = empty_workspace(
            "delete-race-user",
            "prod",
            WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
        );
        workspace.jobs.push(minimal_job("delete-race-job"));
        assert!(super::super::ownership::validate_job_deletion(&workspace.jobs[0]).is_ok());

        let mut position = WatchBotOwnedPosition::default();
        position.accounting.strategy_qty = Some(1);
        position.provider = "kis".to_string();
        position.profile = "prod".to_string();
        position.account = "12345678".to_string();
        position.provenance_source = super::super::ownership::PROVENANCE_FILL.to_string();
        workspace.jobs[0]
            .ownership
            .positions
            .insert("005930".to_string(), position);

        assert!(delete_job_from_workspace(&mut workspace, "delete-race-job").is_err());
        assert_eq!(workspace.jobs.len(), 1);
    }

    #[tokio::test]
    async fn write_fault_rejects_commit_and_restores_live_memory_without_task_start() {
        let test_temp = crate::test_temp::TestTempDir::new("mytradingdesk-watch-write-fault");
        let root_file = test_temp.path().join("fixture-file");
        std::fs::write(&root_file, b"not-a-directory").unwrap();
        let root_text = root_file.to_string_lossy().to_string();
        let manager = WatchBotManager::default();
        let user_id = "write-fault-user";
        let mode = "prod";
        let workspace_kind = WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER;
        let job_id = "write-fault-job";
        let mut workspace = empty_workspace(user_id, mode, workspace_kind);
        workspace.jobs.push(minimal_job(job_id));
        manager
            .inner
            .lock()
            .await
            .workspaces
            .insert(workspace_key(user_id, mode, workspace_kind), workspace);
        let mut updated = minimal_job(job_id);
        updated.config.name = "must-not-commit".to_string();

        assert!(manager
            .persist_job_update(&root_text, user_id, mode, workspace_kind, 0, "", updated,)
            .await
            .is_err());
        let guard = manager.inner.lock().await;
        let current = &guard.workspaces[&workspace_key(user_id, mode, workspace_kind)].jobs[0];
        assert_ne!(current.config.name, "must-not-commit");
        drop(guard);
        assert!(manager.tasks.lock().await.is_empty());
        assert_eq!(std::fs::read(&root_file).unwrap(), b"not-a-directory");
        std::fs::remove_file(root_file).unwrap();
    }

    #[tokio::test]
    async fn live_order_intent_is_fsynced_before_binding_and_survives_reload() {
        let test_temp = crate::test_temp::TestTempDir::new("mytradingdesk-watch-intent");
        let root = test_temp.path().to_path_buf();
        let root_text = root.to_string_lossy().to_string();
        let manager = WatchBotManager::default();
        let user_id = "intent-test-user";
        let mode = "prod";
        let workspace_kind = WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER;
        let job_id = "intent-test-job";
        let mut workspace = empty_workspace(user_id, mode, workspace_kind);
        workspace.jobs.push(minimal_job(job_id));
        manager
            .inner
            .lock()
            .await
            .workspaces
            .insert(workspace_key(user_id, mode, workspace_kind), workspace);

        let intent = WatchBotFill {
            id: "intent-crash-boundary".to_string(),
            timestamp: now_rfc3339(),
            stock_code: "005930".to_string(),
            side: "BUY".to_string(),
            provider: "kis".to_string(),
            profile: "prod".to_string(),
            account: "12345678".to_string(),
            client_intent_id: Some("intent-crash-boundary".to_string()),
            submitted_quantity: Some(2),
            remaining_quantity: Some(2),
            reconciliation_status: Some("intent_persisted".to_string()),
            ..WatchBotFill::default()
        };
        let intent_revision = manager
            .persist_live_order_intent(
                &root_text,
                user_id,
                mode,
                workspace_kind,
                job_id,
                0,
                &intent,
                &WatchBotStockRuntime { code: "005930".into(), ..Default::default() },
            )
            .await
            .unwrap();
        let persisted = load_all_workspaces(&root_text);
        let crash_survivor = &persisted.workspaces[0].jobs[0].fills[0];
        assert_eq!(
            crash_survivor.client_intent_id.as_deref(),
            Some("intent-crash-boundary")
        );
        assert!(crash_survivor.order_id.is_none());
        assert!(has_unresolved_live_order_intent(
            &persisted.workspaces[0].jobs[0].fills
        ));

        manager
            .bind_persisted_live_order_intent(
                &root_text,
                user_id,
                mode,
                workspace_kind,
                job_id,
                intent_revision,
                "intent-crash-boundary",
                "broker-1001",
                Some("org-1001"),
                None,
                None,
                None,
            )
            .await
            .unwrap();
        let rebound = load_all_workspaces(&root_text);
        assert_eq!(
            rebound.workspaces[0].jobs[0].fills[0].order_id.as_deref(),
            Some("broker-1001")
        );
        assert_eq!(
            rebound.workspaces[0].jobs[0].fills[0]
                .broker_org_no
                .as_deref(),
            Some("org-1001")
        );
        assert!(!has_unresolved_live_order_intent(
            &rebound.workspaces[0].jobs[0].fills
        ));

    }
}
