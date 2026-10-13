"""Execute one already-validated analysis request.

Credential setup is intentionally absent: startup secret loading is the only
credential ingress, and a queued request cannot mutate process-global secrets.
"""

from __future__ import annotations

from pathlib import Path
from typing import Any, Callable, Dict, Mapping

from .runtime_artifacts import persist_runtime_artifacts
from .runtime_execution import (
    apply_context_bundle_meta,
    apply_final_state_to_run,
    build_context_bundle_messages,
    finalize_completed_run,
    summarize_context_bundle,
)
from .runtime_graph_run import (
    configure_graph_market_context,
    execute_runtime_graph,
)
from .runtime_setup import (
    ensure_runtime_results_dir,
    prepare_runtime_execution,
)
from tradingagents.context_service import fetch_context_bundle_with_error
from tradingagents.dataflows.config import set_config
from tradingagents.dataflows.market_profile import infer_market_profile
from tradingagents.graph.checkpointer import (
    checkpoint_step,
    clear_all_checkpoints,
    clear_checkpoint,
    get_checkpointer,
    thread_id,
)
from tradingagents.run_constants import REPORT_SECTION_TITLES


def execute_runtime_run(
    run: Any,
    *,
    default_config: Mapping[str, Any],
    append_message_fn: Callable[[Any, str, str], None],
    update_agent_status_fn: Callable[[Any, str, str], None],
    process_chunk_fn: Callable[[Any, Dict[str, Any], Any], None],
    ensure_section_docx_files_fn: Callable[[Any], None],
    ensure_agent_docx_files_fn: Callable[[Any], None],
    rebuild_grouped_sections_fn: Callable[[Any], None],
    refresh_report_views_fn: Callable[[Any], None],
    persist_run_snapshot_fn: Callable[[Any], None],
    results_dir_for_fn: Callable[[Dict[str, Any], str], Path],
) -> None:
    request = run.request
    if request.get("clear_checkpoints"):
        cleared = clear_all_checkpoints(default_config["data_cache_dir"])
        append_message_fn(run, "시스템", f"실행 전 체크포인트 {cleared}개를 삭제했습니다.")

    execution = prepare_runtime_execution(
        run,
        request,
        default_config=dict(default_config),
        append_message_fn=append_message_fn,
        update_agent_status_fn=update_agent_status_fn,
    )
    config = execution["config"]
    stats_handler = execution["stats_handler"]
    analyst_wall_time_tracker = execution["analyst_wall_time_tracker"]
    graph = execution["graph"]

    results_dir = ensure_runtime_results_dir(
        run,
        request,
        results_dir_for_fn=results_dir_for_fn,
    )

    resolved_market_profile = configure_graph_market_context(
        run,
        request,
        config,
        graph,
        infer_market_profile_fn=infer_market_profile,
        set_config_fn=set_config,
    )
    final_state, fetched_context_bundle = execute_runtime_graph(
        graph,
        run,
        request,
        config,
        resolved_market_profile=resolved_market_profile,
        stats_handler=stats_handler,
        wall_time_tracker=analyst_wall_time_tracker,
        fetch_context_bundle_fn=fetch_context_bundle_with_error,
        summarize_context_bundle_fn=summarize_context_bundle,
        apply_context_bundle_meta_fn=apply_context_bundle_meta,
        build_context_bundle_messages_fn=build_context_bundle_messages,
        append_message_fn=append_message_fn,
        process_chunk_fn=process_chunk_fn,
        get_checkpointer_fn=get_checkpointer,
        checkpoint_step_fn=checkpoint_step,
        clear_checkpoint_fn=clear_checkpoint,
        thread_id_fn=thread_id,
    )

    signal = graph.process_signal(final_state["final_trade_decision"])
    report_generated_at = run.started_at or run.created_at
    apply_final_state_to_run(
        run,
        final_state,
        rebuild_grouped_sections_fn=rebuild_grouped_sections_fn,
        ensure_section_docx_files_fn=ensure_section_docx_files_fn,
        ensure_agent_docx_files_fn=ensure_agent_docx_files_fn,
    )
    artifact_bundle = persist_runtime_artifacts(
        final_state,
        run=run,
        request=request,
        results_dir=results_dir,
        results_root=default_config["results_dir"],
        market_profile=resolved_market_profile,
        signal=signal,
        report_generated_at=report_generated_at,
        context_bundle=fetched_context_bundle,
        report_section_titles=REPORT_SECTION_TITLES,
    )

    finalize_completed_run(
        run,
        final_state,
        signal=signal,
        wall_time_summary=analyst_wall_time_tracker.format_summary(),
        report_file=artifact_bundle["report_file"],
        report_docx_file=artifact_bundle["report_docx_file"],
        structured_report_file=artifact_bundle["canonical_structured_report_file"],
        section_docx_files=artifact_bundle["section_docx_files"],
        final_state_log_file=artifact_bundle["final_state_log"],
        rebuild_grouped_sections_fn=rebuild_grouped_sections_fn,
        refresh_report_views_fn=refresh_report_views_fn,
    )
    persist_run_snapshot_fn(run)
