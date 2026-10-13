"""Mutable run state operations and their read-side serializers.

List reads use a lock-only summary serializer. Detail reads retain artifact
repair and Markdown rendering; applying those side effects to polling was
rejected because it made an otherwise read-only queue refresh expensive.
"""

from __future__ import annotations

from typing import Any, Callable, Dict, List

from .runtime_chunk_updates import apply_chunk_state_updates
from .runtime_events import (
    append_message_event,
    append_tool_call_event,
    process_chunk_events,
)
from .runtime_report_access import (
    resolve_run_combined_report_paths,
    resolve_run_saved_report_dir,
)
from .runtime_report_updates import (
    update_agent_status as apply_runtime_agent_status,
    update_individual_report as apply_runtime_individual_report,
    update_report_section as apply_runtime_report_section,
)
from .runtime_sections import rebuild_grouped_sections, refresh_report_views
from .runtime_serialization import serialize_run_payload, serialize_run_summary_payload
from .runtime_storage import (
    ensure_agent_docx_files,
    ensure_section_docx_files,
    update_live_agent_docx,
    update_live_section_docx,
)
from tradingagents.run_constants import (
    INDIVIDUAL_REPORT_TITLES,
    INDIVIDUAL_TO_GROUPED_SECTION,
    REPORT_SECTION_TITLES,
)


def update_runtime_section_docx(run: Any, section_name: str, content: str) -> None:
    update_live_section_docx(
        run,
        section_name,
        content,
        section_titles=REPORT_SECTION_TITLES,
    )


def update_runtime_agent_docx(run: Any, agent_key: str, content: str) -> None:
    update_live_agent_docx(
        run,
        agent_key,
        content,
        agent_titles=INDIVIDUAL_REPORT_TITLES,
    )


def ensure_runtime_section_docx_files(run: Any) -> None:
    ensure_section_docx_files(
        run,
        update_section_docx=update_runtime_section_docx,
    )


def ensure_runtime_agent_docx_files(run: Any) -> None:
    ensure_agent_docx_files(
        run,
        update_agent_docx=update_runtime_agent_docx,
    )


def append_runtime_message(
    run: Any,
    message_type: str,
    content: str,
    *,
    persist_run_snapshot_fn: Callable[[Any], None],
) -> None:
    append_message_event(
        run,
        message_type,
        content,
        persist_run_snapshot=persist_run_snapshot_fn,
    )


def append_runtime_tool_call(
    run: Any,
    tool_name: str,
    args: Any,
    *,
    persist_run_snapshot_fn: Callable[[Any], None],
) -> None:
    append_tool_call_event(
        run,
        tool_name,
        args,
        persist_run_snapshot=persist_run_snapshot_fn,
    )


def update_runtime_agent_status(
    run: Any,
    agent: str,
    status: str,
    *,
    persist_run_snapshot_fn: Callable[[Any], None],
) -> None:
    apply_runtime_agent_status(
        run,
        agent,
        status,
        persist_run_snapshot=persist_run_snapshot_fn,
    )


def update_runtime_report_section(
    run: Any,
    section_name: str,
    content: str,
    *,
    persist_run_snapshot_fn: Callable[[Any], None],
) -> None:
    apply_runtime_report_section(
        run,
        section_name,
        content,
        update_live_section_docx=update_runtime_section_docx,
        refresh_report_views_fn=refresh_report_views,
        persist_run_snapshot=persist_run_snapshot_fn,
    )


def update_runtime_individual_report(
    run: Any,
    agent_key: str,
    content: str,
    *,
    persist_run_snapshot_fn: Callable[[Any], None],
) -> None:
    apply_runtime_individual_report(
        run,
        agent_key,
        content,
        update_live_agent_docx=update_runtime_agent_docx,
        rebuild_grouped_sections_fn=rebuild_grouped_sections,
        refresh_report_views_fn=refresh_report_views,
        ensure_section_docx_files_fn=ensure_runtime_section_docx_files,
        persist_run_snapshot=persist_run_snapshot_fn,
        individual_to_grouped_section=INDIVIDUAL_TO_GROUPED_SECTION,
    )


def process_runtime_chunk(
    run: Any,
    chunk: Dict[str, Any],
    wall_time_tracker: Any,
    *,
    persist_run_snapshot_fn: Callable[[Any], None],
) -> None:
    process_chunk_events(
        run,
        chunk.get("messages", []),
        append_message=lambda current_run, message_type, content: append_runtime_message(
            current_run,
            message_type,
            content,
            persist_run_snapshot_fn=persist_run_snapshot_fn,
        ),
        append_tool_call=lambda current_run, tool_name, args: append_runtime_tool_call(
            current_run,
            tool_name,
            args,
            persist_run_snapshot_fn=persist_run_snapshot_fn,
        ),
    )

    apply_chunk_state_updates(
        run,
        chunk,
        wall_time_tracker,
        update_individual_report=lambda current_run, agent_key, content: update_runtime_individual_report(
            current_run,
            agent_key,
            content,
            persist_run_snapshot_fn=persist_run_snapshot_fn,
        ),
        update_agent_status=lambda current_run, agent, status: update_runtime_agent_status(
            current_run,
            agent,
            status,
            persist_run_snapshot_fn=persist_run_snapshot_fn,
        ),
    )


def serialize_runtime_run(
    run: Any,
    queue_snapshot: List[str],
    *,
    include_logs: bool,
) -> Dict[str, Any]:
    with run.lock:
        ensure_runtime_section_docx_files(run)
        ensure_runtime_agent_docx_files(run)
        combined_paths = resolve_run_combined_report_paths(run)
        return serialize_run_payload(
            run,
            queue_snapshot=queue_snapshot,
            combined_paths=combined_paths,
            include_logs=include_logs,
            has_saved_report_dir=resolve_run_saved_report_dir(run) is not None,
        )


def serialize_runtime_run_summary(
    run: Any,
    queue_snapshot: List[str],
) -> Dict[str, Any]:
    with run.lock:
        return serialize_run_summary_payload(
            run,
            queue_snapshot=queue_snapshot,
        )
