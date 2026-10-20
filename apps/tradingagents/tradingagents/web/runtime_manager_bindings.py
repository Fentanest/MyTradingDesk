"""Bind manager helpers that do not mutate process credential state.

The former request credential callback was rejected because worker execution
could persist or race process-global secrets.
"""

from __future__ import annotations

from functools import partial
from typing import Any

from .runtime_lifecycle import initialize_run_state, prepare_run_for_restart
from .runtime_manager_threads import run_runtime_manager_worker_loop
from .runtime_persisted_runs import load_persisted_runs
from .runtime_report_access import (
    build_run_manifest,
    build_run_structured_report,
    resolve_run_saved_report_dir,
)
from .runtime_restore import (
    build_legacy_summary_restore_seed,
    build_snapshot_restore_seed,
    discover_legacy_summary_paths,
    discover_runtime_snapshot_paths,
)
from .runtime_run_service import execute_runtime_run
from .runtime_sections import (
    rebuild_grouped_sections,
    reconstruct_individual_reports_from_grouped,
    refresh_report_views,
)
from .runtime_state_service import (
    append_runtime_message,
    ensure_runtime_agent_docx_files,
    ensure_runtime_section_docx_files,
    process_runtime_chunk,
    serialize_runtime_run,
    update_runtime_agent_docx,
    update_runtime_agent_status,
    update_runtime_individual_report,
    update_runtime_report_section,
    update_runtime_section_docx,
)
from .runtime_storage import (
    initialize_run_storage,
    persist_run_snapshot,
    results_dir_for,
)


def _initialize_manager_run_storage(manager: Any, run: Any) -> None:
    initialize_run_storage(
        run,
        results_dir=manager._results_dir_for(run.request, run.run_id),
    )


def _persist_manager_run_snapshot(manager: Any, run: Any) -> None:
    persist_run_snapshot(
        run,
        serialize_run=lambda candidate: manager._serialize_run(
            candidate,
            [],
            include_logs=True,
        ),
    )


def _load_manager_persisted_runs(
    manager: Any,
    *,
    results_root: str,
    limit: int = 100,
    analysis_run_cls: Any,
) -> None:
    restored_runs, pending_requeue = load_persisted_runs(
        results_root=results_root,
        limit=limit,
        analysis_run_cls=analysis_run_cls,
        discover_runtime_snapshot_paths_fn=discover_runtime_snapshot_paths,
        build_snapshot_restore_seed_fn=build_snapshot_restore_seed,
        rebuild_grouped_sections_fn=rebuild_grouped_sections,
        reconstruct_individual_reports_from_grouped_fn=reconstruct_individual_reports_from_grouped,
        persist_run_snapshot_fn=manager._persist_run_snapshot,
        prepare_run_for_restart_fn=manager._prepare_run_for_restart,
        discover_legacy_summary_paths_fn=discover_legacy_summary_paths,
        build_legacy_summary_restore_seed_fn=build_legacy_summary_restore_seed,
        refresh_report_views_fn=refresh_report_views,
    )
    manager._runs.update(restored_runs)
    for run in sorted(pending_requeue, key=lambda item: item.created_at or ""):
        manager._queue.append(run.run_id)
        manager._persist_run_snapshot(run)


def _execute_manager_run(
    manager: Any,
    run: Any,
    *,
    default_config: Any,
) -> None:
    execute_runtime_run(
        run,
        default_config=default_config,
        append_message_fn=manager._append_message,
        update_agent_status_fn=manager._update_agent_status,
        process_chunk_fn=manager._process_chunk,
        ensure_section_docx_files_fn=manager._ensure_section_docx_files,
        ensure_agent_docx_files_fn=manager._ensure_agent_docx_files,
        rebuild_grouped_sections_fn=rebuild_grouped_sections,
        refresh_report_views_fn=refresh_report_views,
        persist_run_snapshot_fn=manager._persist_run_snapshot,
        results_dir_for_fn=manager._results_dir_for,
    )


def bind_runtime_manager_private_helpers(manager: Any, *, results_root: str) -> None:
    manager._serialize_run = serialize_runtime_run
    manager._results_dir_for = partial(results_dir_for, results_root=results_root)
    manager._manifest_for_run = build_run_manifest
    manager._structured_report_for_run = build_run_structured_report
    manager._saved_report_dir_for_run = resolve_run_saved_report_dir
    manager._initialize_run_state = initialize_run_state
    manager._prepare_run_for_restart = partial(
        prepare_run_for_restart,
        initialize_run_state_fn=manager._initialize_run_state,
    )
    manager._initialize_run_storage = partial(_initialize_manager_run_storage, manager)
    manager._persist_run_snapshot = partial(_persist_manager_run_snapshot, manager)


def bind_runtime_manager_runtime_helpers(
    manager: Any,
    *,
    results_root: str,
    default_config: Any,
    analysis_run_cls: Any,
) -> None:
    manager._load_persisted_runs = partial(
        _load_manager_persisted_runs,
        manager,
        results_root=results_root,
        analysis_run_cls=analysis_run_cls,
    )
    manager._execute_run = partial(
        _execute_manager_run,
        manager,
        default_config=default_config,
    )
    # partial로 manager를 캡처해야 한다. 이전엔 함수 참조만 할당해서
    # self._run_worker_loop()가 manager 인자 없이 호출 → TypeError로 워커 스레드가
    # 기동 직후 즉사 → 모든 run이 queued에 영구 정지했다(_execute_run과 동일 패턴).
    manager._run_worker_loop = partial(run_runtime_manager_worker_loop, manager)


def bind_runtime_manager_callbacks(manager: Any) -> None:
    manager._update_live_section_docx = update_runtime_section_docx
    manager._update_live_agent_docx = update_runtime_agent_docx
    manager._ensure_section_docx_files = ensure_runtime_section_docx_files
    manager._ensure_agent_docx_files = ensure_runtime_agent_docx_files
    manager._append_message = partial(
        append_runtime_message,
        persist_run_snapshot_fn=manager._persist_run_snapshot,
    )
    manager._update_agent_status = partial(
        update_runtime_agent_status,
        persist_run_snapshot_fn=manager._persist_run_snapshot,
    )
    manager._update_report_section = partial(
        update_runtime_report_section,
        persist_run_snapshot_fn=manager._persist_run_snapshot,
    )
    manager._update_individual_report = partial(
        update_runtime_individual_report,
        persist_run_snapshot_fn=manager._persist_run_snapshot,
    )
    manager._process_chunk = partial(
        process_runtime_chunk,
        persist_run_snapshot_fn=manager._persist_run_snapshot,
    )
    manager._serialize_run = serialize_runtime_run


def bind_runtime_manager_config_helpers(
    manager: Any,
    *,
    build_runtime_model_options_fn: Any,
    default_backend_url_fn: Any,
    fetch_openrouter_models_fn: Any,
    get_model_options_fn: Any,
) -> None:
    manager._default_backend_url = default_backend_url_fn
    manager._fetch_openrouter_models = partial(
        fetch_openrouter_models_fn,
        manager._openrouter_cache,
    )
    manager._get_model_options = partial(
        build_runtime_model_options_fn,
        get_model_options_fn=get_model_options_fn,
        fetch_openrouter_models_fn=manager._fetch_openrouter_models,
    )
