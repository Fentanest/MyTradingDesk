//! WTS #43 — durable create-job idempotency across lost responses, concurrency, and restarts.

use std::sync::Arc;

use axum::extract::State;
use axum::http::StatusCode;
use axum::Json;
use chrono::{DateTime, Duration, Utc};
use serde_json::json;

use super::*;
use crate::state::EngineState;

fn state_with_strategy(root: &std::path::Path) -> Arc<EngineState> {
    let fixture: serde_json::Value = serde_json::from_str(include_str!(
        "../../../../../contracts/strategy/fixtures/F19-duplicate-fingerprint.json"
    ))
    .unwrap();
    let state = EngineState {
        data_root: root.to_string_lossy().into_owned(),
        ..Default::default()
    };
    let path = crate::strategy_candidates(&state.data_root, "idem-sma").remove(0);
    std::fs::create_dir_all(path.parent().unwrap()).unwrap();
    std::fs::write(
        path,
        serde_yaml::to_string(&fixture["documents"]["D0"]).unwrap(),
    )
    .unwrap();
    Arc::new(state)
}

fn create_request(
    workspace_kind: &str,
    client_request_id: Option<&str>,
    quantity_per_trade: u64,
    enabled: bool,
) -> UpsertWatchBotJobRequest {
    let mut payload = json!({
        "user_id": "idem-user",
        "mode": "prod",
        "workspace_kind": workspace_kind,
        "id": "",
        "name": "멱등 테스트 작업",
        "strategy_id": "idem-sma",
        "strategy_name": "Idempotency SMA",
        "strategy_kind": "yaml",
        "stocks": [{"code": "005930", "name": "삼성전자", "exchange": "kospi"}],
        "quantity_per_trade": quantity_per_trade,
        "signal_timeframe": "1d",
        "market_session": "J",
        "execution_provider": "kis",
        "dry_run": workspace_kind == WATCH_BOT_WORKSPACE_KIND_DRY_RUN,
        "enabled": enabled,
        "live_confirmed": false
    });
    if let Some(id) = client_request_id {
        payload["client_request_id"] = json!(id);
    }
    serde_json::from_value(payload).unwrap()
}

#[tokio::test]
async fn response_loss_retry_reuses_job_and_rejects_conflict_invalid_and_deleted() {
    let test_temp = crate::test_temp::TestTempDir::new("wts43-retry");
    let state = state_with_strategy(test_temp.path());
    state.watch_bot.bootstrap(state.clone()).await;

    // 1. Disabled live-order job creation + retry with same key (even with live_confirmed toggled).
    let first = state
        .watch_bot
        .upsert_job(
            state.clone(),
            create_request(WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER, Some("req-live-1"), 2, false),
        )
        .await
        .unwrap();
    let stored_before_retry = state
        .watch_bot
        .get_job(
            "idem-user",
            "prod",
            WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
            &first.config.id,
        )
        .await
        .unwrap();
    let mut retry_req =
        create_request(WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER, Some("  req-live-1  "), 2, false);
    retry_req.live_confirmed = true;
    let replayed = state
        .watch_bot
        .upsert_job(state.clone(), retry_req)
        .await
        .unwrap();
    assert_eq!(replayed.config.id, first.config.id);
    assert_eq!(
        replayed.runtime.state_revision,
        stored_before_retry.runtime.state_revision
    );

    let jobs = state
        .watch_bot
        .list_jobs(&state, "idem-user", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER)
        .await
        .unwrap();
    assert_eq!(jobs.len(), 1);

    // 2. Same client_request_id with different input -> HTTP 409 Conflict.
    let conflict = crate::watch_bot_api::auto_trading_upsert_job(
        State(state.clone()),
        Json(serde_json::to_value(create_request(
            WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
            Some("req-live-1"),
            5,
            false,
        )).unwrap()),
    )
    .await
    .unwrap_err();
    assert_eq!(conflict.0, StatusCode::CONFLICT);
    assert_eq!(conflict.1.0["status"], "error");

    // 3. Invalid client_request_id (blank / >128 chars) -> HTTP 400 Bad Request.
    for bad_id in ["", "   ", &"x".repeat(129)] {
        let invalid = crate::watch_bot_api::auto_trading_upsert_job(
            State(state.clone()),
            Json(serde_json::to_value(create_request(
                WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
                Some(bad_id),
                2,
                false,
            )).unwrap()),
        )
        .await
        .unwrap_err();
        assert_eq!(invalid.0, StatusCode::BAD_REQUEST, "bad_id len={}", bad_id.len());
        assert_eq!(invalid.1.0["status"], "error");
    }

    // 4. Updating an existing job (non-empty id) works by job id even if client_request_id is sent.
    let mut update_req =
        create_request(WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER, Some("req-live-1"), 7, false);
    update_req.id = first.config.id.clone();
    let updated = state
        .watch_bot
        .upsert_job(state.clone(), update_req)
        .await
        .unwrap();
    assert_eq!(updated.config.id, first.config.id);
    assert_eq!(updated.config.quantity_per_trade, Some(7));

    // 5. After deleting the job, reusing the old create key fails with 409 instead of recreating.
    state
        .watch_bot
        .delete_job(
            state.clone(),
            "idem-user",
            "prod",
            WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
            &first.config.id,
        )
        .await
        .unwrap();
    let deleted_retry = crate::watch_bot_api::auto_trading_upsert_job(
        State(state.clone()),
        Json(serde_json::to_value(create_request(
            WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
            Some("req-live-1"),
            2,
            false,
        )).unwrap()),
    )
    .await
    .unwrap_err();
    assert_eq!(deleted_retry.0, StatusCode::CONFLICT);
    let jobs_after_delete = state
        .watch_bot
        .list_jobs(&state, "idem-user", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER)
        .await
        .unwrap();
    assert!(jobs_after_delete.is_empty());
}

#[tokio::test]
async fn concurrent_two_requests_with_same_key_create_only_one_job() {
    let test_temp = crate::test_temp::TestTempDir::new("wts43-concurrent");
    let state = state_with_strategy(test_temp.path());
    state.watch_bot.bootstrap(state.clone()).await;

    let req1 = create_request(
        WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
        Some("req-concurrent-1"),
        3,
        false,
    );
    let req2 = create_request(
        WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
        Some("req-concurrent-1"),
        3,
        false,
    );
    let (res1, res2) = tokio::join!(
        state.watch_bot.upsert_job(state.clone(), req1),
        state.watch_bot.upsert_job(state.clone(), req2),
    );
    let job1 = res1.unwrap();
    let job2 = res2.unwrap();
    assert_eq!(job1.config.id, job2.config.id);

    let key = workspace_key("idem-user", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER);
    let guard = state.watch_bot.inner.lock().await;
    let workspace = &guard.workspaces[&key];
    assert_eq!(workspace.jobs.len(), 1);
    assert_eq!(workspace.create_intents.len(), 1);
}

#[tokio::test]
async fn restart_retry_reuses_persisted_intent_prunes_after_24h_and_loads_legacy_json() {
    let test_temp = crate::test_temp::TestTempDir::new("wts43-restart");
    let root = test_temp.path().to_path_buf();
    let t0: DateTime<Utc> = "2026-12-10T00:00:00Z".parse().unwrap();

    // Legacy workspace JSON without `create_intents` field must deserialize and bootstrap cleanly.
    let legacy_json = json!({
        "user_id": "idem-user",
        "mode": "prod",
        "workspace_kind": WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
        "kill_switch": false,
        "settings": {"paper_starting_cash": 10000000},
        "updated_at": t0.to_rfc3339(),
        "job_revision_clock": 0,
        "jobs": []
    });
    let parsed_legacy: WatchBotWorkspaceFile = serde_json::from_value(legacy_json.clone()).unwrap();
    assert!(parsed_legacy.create_intents.is_empty());
    let ws_path = super::persistence::workspace_file_path(
        root.to_str().unwrap(),
        "idem-user",
        "prod",
        WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
    );
    std::fs::create_dir_all(ws_path.parent().unwrap()).unwrap();
    std::fs::write(&ws_path, serde_json::to_vec_pretty(&legacy_json).unwrap()).unwrap();

    // First engine lifecycle: create job with client_request_id at t0, then drop EngineState.
    let created_id = {
        let state = state_with_strategy(&root);
        state.watch_bot.bootstrap(state.clone()).await;
        let created = state
            .watch_bot
            .upsert_job_at(
                state.clone(),
                create_request(
                    WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
                    Some("req-restart-1"),
                    4,
                    false,
                ),
                t0,
            )
            .await
            .unwrap();
        created.config.id
    };

    // Second engine lifecycle (full restart): bootstrap from disk, retry within 24h -> same job.
    let restarted = state_with_strategy(&root);
    restarted.watch_bot.bootstrap(restarted.clone()).await;

    let before_expiry = t0 + Duration::hours(23) + Duration::minutes(59);
    let replayed = restarted
        .watch_bot
        .upsert_job_at(
            restarted.clone(),
            create_request(
                WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
                Some("req-restart-1"),
                4,
                false,
            ),
            before_expiry,
        )
        .await
        .unwrap();
    assert_eq!(replayed.config.id, created_id);
    let jobs = restarted
        .watch_bot
        .list_jobs(
            &restarted,
            "idem-user",
            "prod",
            WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
        )
        .await
        .unwrap();
    assert_eq!(jobs.len(), 1);

    // At 24h boundary: expired record is pruned when recording a new intent.
    let at_expiry = t0 + Duration::hours(24);
    let second = restarted
        .watch_bot
        .upsert_job_at(
            restarted.clone(),
            create_request(
                WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER,
                Some("req-after-24h"),
                6,
                false,
            ),
            at_expiry,
        )
        .await
        .unwrap();
    assert_ne!(second.config.id, created_id);
    let key = workspace_key("idem-user", "prod", WATCH_BOT_WORKSPACE_KIND_LIVE_ORDER);
    let guard = restarted.watch_bot.inner.lock().await;
    let workspace = &guard.workspaces[&key];
    assert_eq!(workspace.jobs.len(), 2);
    assert_eq!(workspace.create_intents.len(), 1);
    assert_eq!(workspace.create_intents[0].client_request_id, "req-after-24h");
}

#[tokio::test]
async fn enabled_dry_run_replay_returns_existing_without_duplicate_spawn_or_resave() {
    let test_temp = crate::test_temp::TestTempDir::new("wts43-enabled-replay");
    let state = state_with_strategy(test_temp.path());
    state.watch_bot.bootstrap(state.clone()).await;

    let first = state
        .watch_bot
        .upsert_job(
            state.clone(),
            create_request(WATCH_BOT_WORKSPACE_KIND_DRY_RUN, Some("req-dry-enabled"), 1, true),
        )
        .await
        .unwrap();
    let stored_before = state
        .watch_bot
        .get_job("idem-user", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN, &first.config.id)
        .await
        .unwrap();
    let rev_before = stored_before.runtime.state_revision;
    let cycles_before = stored_before.runtime.total_cycles;

    let replayed = state
        .watch_bot
        .upsert_job(
            state.clone(),
            create_request(WATCH_BOT_WORKSPACE_KIND_DRY_RUN, Some("req-dry-enabled"), 1, true),
        )
        .await
        .unwrap();
    assert_eq!(replayed.config.id, first.config.id);
    assert_eq!(replayed.runtime.state_revision, rev_before);
    assert_eq!(replayed.runtime.total_cycles, cycles_before);

    let jobs = state
        .watch_bot
        .list_jobs(&state, "idem-user", "prod", WATCH_BOT_WORKSPACE_KIND_DRY_RUN)
        .await
        .unwrap();
    assert_eq!(jobs.len(), 1);
    // Cleanly stop background task before test temp dir drops.
    let _ = state
        .watch_bot
        .stop_job_with_state(
            state.clone(),
            "idem-user",
            "prod",
            WATCH_BOT_WORKSPACE_KIND_DRY_RUN,
            &first.config.id,
        )
        .await;
}
