//! WTS #136 Slice 2 — `strategy_id` 작업의 전략 스냅샷 고정·무결성.

use std::sync::Arc;

use serde_json::json;

use super::*;
use crate::state::EngineState;

fn write_strategy(state: &EngineState, id: &str, doc: &serde_json::Value) {
    let path = crate::strategy_candidates(&state.data_root, id).remove(0);
    std::fs::create_dir_all(path.parent().unwrap()).unwrap();
    std::fs::write(path, serde_yaml::to_string(doc).unwrap()).unwrap();
}

fn fixture_doc() -> serde_json::Value {
    let fixture: serde_json::Value = serde_json::from_str(include_str!(
        "../../../../../contracts/strategy/fixtures/F19-duplicate-fingerprint.json"
    ))
    .unwrap();
    fixture["documents"]["D0"].clone()
}

fn state_with_strategy(root: &std::path::Path) -> Arc<EngineState> {
    let state = EngineState {
        data_root: root.to_string_lossy().into_owned(),
        ..Default::default()
    };
    write_strategy(&state, "snap-sma", &fixture_doc());
    Arc::new(state)
}

fn request(id: &str, strategy_id: &str) -> UpsertWatchBotJobRequest {
    serde_json::from_value(json!({
        "user_id": "snap-user", "mode": "prod",
        "workspace_kind": WATCH_BOT_WORKSPACE_KIND_DRY_RUN,
        "id": id, "name": "스냅샷 작업",
        "strategy_id": strategy_id, "strategy_name": "Snap", "strategy_kind": "yaml",
        "stocks": [{"code": "005930", "name": "삼성전자", "exchange": "kospi"}],
        "quantity_per_trade": 1, "signal_timeframe": "1d", "market_session": "J",
        "execution_provider": "kis", "dry_run": true, "enabled": false,
        "live_confirmed": false
    }))
    .unwrap()
}

fn config_for(strategy_id: &str) -> WatchBotJobConfig {
    serde_json::from_value(json!({
        "id": "j", "name": "j", "strategy_id": strategy_id, "strategy_name": "s"
    }))
    .unwrap()
}

#[test]
fn capture_pins_disk_and_load_ignores_later_disk_change() {
    let dir = crate::test_temp::TestTempDir::new("snap-capture");
    let state = state_with_strategy(dir.path());
    let mut config = config_for("snap-sma");
    decision::capture_strategy_snapshot(&state, &mut config).unwrap();
    let hash = config.strategy_snapshot_sha256.clone().unwrap();
    assert_eq!(hash.len(), 64);
    let pinned = decision::load_job_strategy_raw(&state, &config).unwrap();
    // 디스크가 바뀌거나 사라져도 고정된 작업은 영향받지 않는다.
    let mut changed = fixture_doc();
    changed["metadata"]["name"] = json!("changed-on-disk");
    write_strategy(&state, "snap-sma", &changed);
    assert_eq!(decision::load_job_strategy_raw(&state, &config).unwrap(), pinned);
    // 실행 중 보존은 디스크를 다시 읽지 않는다.
    decision::preserve_or_capture_strategy_snapshot(&state, &mut config).unwrap();
    assert_eq!(config.strategy_snapshot_sha256.as_deref(), Some(hash.as_str()));
    // 새로 고정하면 디스크 변경이 반영된다.
    decision::capture_strategy_snapshot(&state, &mut config).unwrap();
    assert_ne!(config.strategy_snapshot_sha256.as_deref(), Some(hash.as_str()));
}

#[test]
fn tampered_or_unhashed_snapshot_fails_closed() {
    let dir = crate::test_temp::TestTempDir::new("snap-tamper");
    let state = state_with_strategy(dir.path());
    let mut config = config_for("snap-sma");
    decision::capture_strategy_snapshot(&state, &mut config).unwrap();
    let mut tampered = config.clone();
    tampered.strategy_snapshot_yaml.as_mut().unwrap().push_str("\n# x\n");
    assert!(decision::load_job_strategy_raw(&state, &tampered).is_err());
    assert!(decision::preserve_or_capture_strategy_snapshot(&state, &mut tampered).is_err());
    let mut unhashed = config.clone();
    unhashed.strategy_snapshot_sha256 = None;
    assert!(decision::load_job_strategy_raw(&state, &unhashed).is_err());
}

#[test]
fn legacy_none_backfills_once_and_missing_file_fails() {
    let dir = crate::test_temp::TestTempDir::new("snap-legacy");
    let state = state_with_strategy(dir.path());
    let mut config = config_for("snap-sma");
    assert!(config.strategy_snapshot_yaml.is_none());
    decision::preserve_or_capture_strategy_snapshot(&state, &mut config).unwrap();
    assert!(config.strategy_snapshot_sha256.is_some());
    let mut missing = config_for("no-such-strategy");
    assert!(decision::preserve_or_capture_strategy_snapshot(&state, &mut missing).is_err());
    assert!(missing.strategy_snapshot_yaml.is_none());
}

#[test]
fn builder_state_job_clears_snapshot() {
    let dir = crate::test_temp::TestTempDir::new("snap-builder");
    let state = state_with_strategy(dir.path());
    let mut config = config_for("snap-sma");
    decision::capture_strategy_snapshot(&state, &mut config).unwrap();
    config.builder_state = Some(json!({}));
    decision::capture_strategy_snapshot(&state, &mut config).unwrap();
    assert!(config.strategy_snapshot_yaml.is_none() && config.strategy_snapshot_sha256.is_none());
}

#[test]
fn requirement_revision_includes_hash_only_when_present() {
    let dir = crate::test_temp::TestTempDir::new("snap-revision");
    let state = state_with_strategy(dir.path());
    let mut config = config_for("snap-sma");
    let without = observation::requirements_revision(&config);
    decision::capture_strategy_snapshot(&state, &mut config).unwrap();
    let with_hash = observation::requirements_revision(&config);
    assert_ne!(without, with_hash);
    config.strategy_snapshot_sha256 = None;
    assert_eq!(without, observation::requirements_revision(&config));
}

#[tokio::test]
async fn upsert_captures_and_refreshes_when_disabled_or_strategy_changes() {
    let dir = crate::test_temp::TestTempDir::new("snap-upsert");
    let state = state_with_strategy(dir.path());
    let mut other = fixture_doc();
    other["metadata"]["name"] = json!("other-strategy");
    write_strategy(&state, "snap-other", &other);
    state.watch_bot.bootstrap(state.clone()).await;

    let created = state.watch_bot.upsert_job(state.clone(), request("", "snap-sma")).await.unwrap();
    let first = created.config.strategy_snapshot_sha256.clone().expect("created job pins a snapshot");
    assert!(created.config.strategy_snapshot_yaml.is_some());

    let mut changed = fixture_doc();
    changed["metadata"]["name"] = json!("changed-on-disk");
    write_strategy(&state, "snap-sma", &changed);

    // 비활성 편집은 디스크에서 새로 고정한다.
    let edited = state.watch_bot
        .upsert_job(state.clone(), request(&created.config.id, "snap-sma")).await.unwrap();
    let second = edited.config.strategy_snapshot_sha256.clone().unwrap();
    assert_ne!(first, second);

    // 전략 id 변경도 새로 고정한다.
    let switched = state.watch_bot
        .upsert_job(state.clone(), request(&created.config.id, "snap-other")).await.unwrap();
    assert_ne!(switched.config.strategy_snapshot_sha256.unwrap(), second);
}

#[tokio::test]
async fn summary_exposes_hash_without_yaml_body() {
    let dir = crate::test_temp::TestTempDir::new("snap-summary");
    let state = state_with_strategy(dir.path());
    state.watch_bot.bootstrap(state.clone()).await;
    let created = state.watch_bot.upsert_job(state.clone(), request("", "snap-sma")).await.unwrap();
    let expected = created.config.strategy_snapshot_sha256.clone().unwrap();
    let summary = workspace::job_summary(&created);
    let value = serde_json::to_value(&summary).unwrap();
    assert_eq!(value["strategy_snapshot_sha256"], json!(expected));
    assert!(!value.to_string().contains("strategy_snapshot_yaml"));
}

#[tokio::test]
async fn start_job_recaptures_before_validation_and_rejects_missing_file() {
    let dir = crate::test_temp::TestTempDir::new("snap-start");
    let state = state_with_strategy(dir.path());
    state.watch_bot.bootstrap(state.clone()).await;
    let created = state.watch_bot.upsert_job(state.clone(), request("", "snap-sma")).await.unwrap();
    let pinned = created.config.strategy_snapshot_sha256.clone().unwrap();
    // 디스크 파일이 사라지면 시작 전 캡처에서 거절된다(검증 단계까지 가지 않는다).
    let path = crate::strategy_candidates(&state.data_root, "snap-sma").remove(0);
    std::fs::remove_file(&path).unwrap();
    let err = state.watch_bot
        .start_job(state.clone(), "snap-user", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN, &created.config.id, false, "kis", "")
        .await
        .unwrap_err();
    assert!(err.contains("snap-sma"), "{err}");
    let stored = state.watch_bot
        .get_job("snap-user", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN, &created.config.id)
        .await;
    let job = stored.expect("job must still exist");
    assert!(!job.config.enabled);
    assert_eq!(job.config.strategy_snapshot_sha256.as_deref(), Some(pinned.as_str()));
}

/// 비활성 작업을 만든 뒤 파일을 직접 "실행 중이던 작업"으로 바꾸고, 새 프로세스처럼 bootstrap 한다.
async fn bootstrap_running(
    mutate: impl FnOnce(&mut WatchBotPersistedJob),
    disk_change: bool,
) -> (Arc<EngineState>, WatchBotPersistedJob, crate::test_temp::TestTempDir) {
    let dir = crate::test_temp::TestTempDir::new("snap-bootstrap");
    let first = state_with_strategy(dir.path());
    first.watch_bot.bootstrap(first.clone()).await;
    let created = first.watch_bot.upsert_job(first.clone(), request("", "snap-sma")).await.unwrap();
    let mut loaded = persistence::load_all_workspaces(&first.data_root);
    let mut workspace = loaded.workspaces.remove(0);
    let job = workspace.jobs.iter_mut().find(|j| j.config.id == created.config.id).unwrap();
    job.config.enabled = true;
    mutate(job);
    persistence::save_workspace_file_with_head(&first.data_root, &mut workspace).unwrap();
    if disk_change {
        let mut changed = fixture_doc();
        changed["metadata"]["name"] = json!("changed-on-disk");
        write_strategy(&first, "snap-sma", &changed);
    }
    let second = Arc::new(EngineState {
        data_root: first.data_root.clone(),
        ..Default::default()
    });
    second.watch_bot.bootstrap(second.clone()).await;
    let job = second
        .watch_bot
        .get_job("snap-user", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN, &created.config.id)
        .await
        .unwrap();
    (second, job, dir)
}

async fn bootstrap_after(
    mutate: impl FnOnce(&mut WatchBotPersistedJob),
    disk_change: bool,
) -> WatchBotPersistedJob {
    bootstrap_running(mutate, disk_change).await.1
}

#[tokio::test]
async fn bootstrap_preserves_valid_snapshot_and_fail_closes_tampered_one() {
    let kept = bootstrap_after(|_| {}, true).await;
    let kept_yaml = kept.config.strategy_snapshot_yaml.clone().unwrap();
    assert!(!kept_yaml.contains("changed-on-disk"));
    assert_eq!(kept.runtime.last_error, None, "{:?}", kept.runtime.last_error);

    let tampered = bootstrap_after(
        |job| job.config.strategy_snapshot_yaml.as_mut().unwrap().push_str("\n# x\n"),
        false,
    )
    .await;
    assert!(!tampered.config.enabled);
    assert_eq!(tampered.runtime.status, "error");
    assert!(tampered.runtime.last_error.is_some());
}

#[tokio::test]
async fn bootstrap_backfills_legacy_job_snapshot() {
    let filled = bootstrap_after(
        |job| {
            job.config.strategy_snapshot_yaml = None;
            job.config.strategy_snapshot_sha256 = None;
        },
        false,
    )
    .await;
    assert!(filled.config.strategy_snapshot_sha256.is_some());
    assert_eq!(filled.runtime.last_error, None);
}

fn disk_edit(state: &EngineState) {
    let mut changed = fixture_doc();
    changed["metadata"]["name"] = json!("changed-on-disk");
    write_strategy(state, "snap-sma", &changed);
}

#[tokio::test]
async fn restart_request_on_running_job_keeps_pinned_snapshot() {
    let (state, running, _dir) = bootstrap_running(|_| {}, false).await;
    assert!(running.config.enabled, "fixture must be a running job");
    let pinned = running.config.strategy_snapshot_sha256.clone().unwrap();
    disk_edit(&state);
    let _ = state
        .watch_bot
        .start_job(state.clone(), "snap-user", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN, &running.config.id, false, "kis", "")
        .await;
    let after = state.watch_bot
        .get_job("snap-user", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN, &running.config.id)
        .await
        .unwrap();
    assert_eq!(after.config.strategy_snapshot_sha256.as_deref(), Some(pinned.as_str()));
    assert_eq!(after.config.strategy_snapshot_yaml, running.config.strategy_snapshot_yaml);
}

#[tokio::test]
async fn running_edit_with_same_strategy_keeps_pinned_snapshot() {
    let (state, running, _dir) = bootstrap_running(|_| {}, false).await;
    assert!(running.config.enabled, "fixture must be a running job");
    let pinned = running.config.strategy_snapshot_sha256.clone().unwrap();
    disk_edit(&state);
    let mut edit = request(&running.config.id, "snap-sma");
    edit.enabled = true;
    let _ = state.watch_bot.upsert_job(state.clone(), edit).await;
    let after = state.watch_bot
        .get_job("snap-user", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN, &running.config.id)
        .await
        .unwrap();
    assert_eq!(after.config.strategy_snapshot_sha256.as_deref(), Some(pinned.as_str()));
}

#[tokio::test]
async fn half_corrupt_snapshot_is_rejected_and_stops_bootstrap() {
    let dir = crate::test_temp::TestTempDir::new("snap-half");
    let state = state_with_strategy(dir.path());
    let mut config = config_for("snap-sma");
    decision::capture_strategy_snapshot(&state, &mut config).unwrap();
    config.strategy_snapshot_yaml = None;
    assert!(decision::load_job_strategy_raw(&state, &config).is_err());
    assert!(decision::preserve_or_capture_strategy_snapshot(&state, &mut config).is_err());

    let stopped = bootstrap_after(|job| job.config.strategy_snapshot_yaml = None, false).await;
    assert!(!stopped.config.enabled);
    assert_eq!(stopped.runtime.status, "error");
    assert!(stopped.runtime.last_error.is_some());
}

#[tokio::test]
async fn api_view_hides_snapshot_yaml_but_storage_keeps_it() {
    let dir = crate::test_temp::TestTempDir::new("snap-api");
    let state = state_with_strategy(dir.path());
    state.watch_bot.bootstrap(state.clone()).await;
    let created = state.watch_bot.upsert_job(state.clone(), request("", "snap-sma")).await.unwrap();
    let view = crate::watch_bot_api::public_json(&created);
    assert!(!view.to_string().contains("strategy_snapshot_yaml"));
    assert_eq!(
        view["config"]["strategy_snapshot_sha256"],
        json!(created.config.strategy_snapshot_sha256)
    );
    let stored = persistence::load_all_workspaces(&state.data_root)
        .workspaces
        .remove(0)
        .jobs
        .remove(0);
    assert!(stored.config.strategy_snapshot_yaml.is_some());
}
