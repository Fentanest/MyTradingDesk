"""Runtime read boundary for lightweight lists and artifact-rich details.

List snapshots are serialized through a dedicated summary function. Taking a
single snapshot and then rendering every report was rejected because it kept
lock time short but still made each client poll CPU- and payload-heavy.
"""

from __future__ import annotations

from collections.abc import Callable, Mapping, MutableMapping, MutableSequence
from pathlib import Path
from typing import Any, Literal

from tradingagents.report_manifest import load_structured_report, ticker_aliases

from .runtime_manager_api import (
    build_manager_meta,
    build_report_lookup_results,
    resolve_structured_report_payload,
)
from .runtime_query_api import (
    build_run_detail_payload,
    build_run_list_payloads,
    lookup_reports_for_runs,
    resolve_optional_run_value,
)
from .runtime_report_access import (
    resolve_run_agent_docx_file,
    resolve_run_report_docx_file,
    resolve_run_report_file,
    resolve_run_section_docx_file,
)


def queue_length(lock: Any, queue: MutableSequence[str]) -> int:
    with lock:
        return len(queue)


def get_runtime_meta(
    lock: Any,
    queue: MutableSequence[str],
    *,
    provider_options: list[dict[str, Any]],
    provider_api_key_env: Mapping[str, str],
    analyst_options: list[dict[str, Any]],
    research_depth_options: list[dict[str, Any]],
    output_language_options: list[dict[str, Any]],
    default_config: Mapping[str, Any],
    build_model_options_fn: Callable[[str, str], list[dict[str, str]]],
    get_api_key_env_fn: Callable[[str], str | None],
    fetch_announcements_fn: Callable[[], Any],
    build_manager_meta_fn: Callable[..., dict[str, Any]] = build_manager_meta,
) -> dict[str, Any]:
    return build_manager_meta_fn(
        provider_options=provider_options,
        provider_api_key_env=provider_api_key_env,
        analyst_options=analyst_options,
        research_depth_options=research_depth_options,
        output_language_options=output_language_options,
        default_config=default_config,
        queue_length=queue_length(lock, queue),
        build_model_options_fn=build_model_options_fn,
        get_api_key_env_fn=get_api_key_env_fn,
        fetch_announcements_fn=fetch_announcements_fn,
    )


def snapshot_runs_and_queue(
    lock: Any,
    runs: MutableMapping[str, Any],
    queue: MutableSequence[str],
    *,
    mapping: bool = False,
) -> tuple[Any, list[str]]:
    with lock:
        run_snapshot = dict(runs) if mapping else list(runs.values())
        queue_snapshot = list(queue)
    return run_snapshot, queue_snapshot


def list_runtime_runs(
    lock: Any,
    runs: MutableMapping[str, Any],
    queue: MutableSequence[str],
    *,
    serialize_run_summary_fn: Callable[..., dict[str, Any]],
) -> list[dict[str, Any]]:
    run_snapshot, queue_snapshot = snapshot_runs_and_queue(lock, runs, queue)
    return build_run_list_payloads(
        run_snapshot,
        queue_snapshot,
        serialize_run_summary_fn=serialize_run_summary_fn,
    )


def get_runtime_run_detail(
    run_id: str,
    lock: Any,
    runs: MutableMapping[str, Any],
    queue: MutableSequence[str],
    *,
    serialize_run_fn: Callable[..., dict[str, Any]],
) -> dict[str, Any]:
    run_snapshot, queue_snapshot = snapshot_runs_and_queue(
        lock,
        runs,
        queue,
        mapping=True,
    )
    return build_run_detail_payload(
        run_id,
        run_snapshot,
        queue_snapshot,
        serialize_run_fn=serialize_run_fn,
    )


def _resolve_runtime_run_artifact_file(
    run_id: str,
    lock: Any,
    runs: MutableMapping[str, Any],
    *,
    resolver_fn: Callable[[Any], Path | None],
) -> Path | None:
    run_snapshot, _ = snapshot_runs_and_queue(lock, runs, [], mapping=True)
    return resolve_optional_run_value(
        run_id,
        run_snapshot,
        resolver_fn=resolver_fn,
    )


def resolve_runtime_report_file(
    run_id: str,
    lock: Any,
    runs: MutableMapping[str, Any],
) -> Path | None:
    return _resolve_runtime_run_artifact_file(
        run_id,
        lock,
        runs,
        resolver_fn=resolve_run_report_file,
    )


def resolve_runtime_report_docx_file(
    run_id: str,
    lock: Any,
    runs: MutableMapping[str, Any],
) -> Path | None:
    return _resolve_runtime_run_artifact_file(
        run_id,
        lock,
        runs,
        resolver_fn=resolve_run_report_docx_file,
    )


def resolve_runtime_structured_report(
    run_id: str,
    lock: Any,
    runs: MutableMapping[str, Any],
    *,
    saved_report_dir_for_run_fn: Callable[[Any], Path | None],
) -> dict[str, Any] | None:
    run_snapshot, _ = snapshot_runs_and_queue(lock, runs, [], mapping=True)
    return resolve_optional_run_value(
        run_id,
        run_snapshot,
        resolver_fn=lambda run: resolve_structured_report_payload(
            run,
            saved_report_dir_for_run_fn=saved_report_dir_for_run_fn,
            load_structured_report_fn=load_structured_report,
        ),
    )


def _resolve_runtime_docx_file(
    run_id: str,
    item_key: str,
    lock: Any,
    runs: MutableMapping[str, Any],
    *,
    scope: Literal["section", "agent"],
) -> Path | None:
    resolver_fn = (
        resolve_run_section_docx_file
        if scope == "section"
        else resolve_run_agent_docx_file
    )
    return _resolve_runtime_run_artifact_file(
        run_id,
        lock,
        runs,
        resolver_fn=lambda run: resolver_fn(run, item_key),
    )


def resolve_runtime_section_docx_file(
    run_id: str,
    section_key: str,
    lock: Any,
    runs: MutableMapping[str, Any],
) -> Path | None:
    return _resolve_runtime_docx_file(
        run_id,
        section_key,
        lock,
        runs,
        scope="section",
    )


def resolve_runtime_agent_docx_file(
    run_id: str,
    agent_key: str,
    lock: Any,
    runs: MutableMapping[str, Any],
) -> Path | None:
    return _resolve_runtime_docx_file(
        run_id,
        agent_key,
        lock,
        runs,
        scope="agent",
    )


def lookup_runtime_reports(
    ticker: str,
    lock: Any,
    runs: MutableMapping[str, Any],
    *,
    analysis_date: str | None,
    limit: int,
    manifest_for_run_fn: Callable[[Any], dict[str, Any]],
    structured_report_for_run_fn: Callable[[Any], dict[str, Any] | None],
) -> dict[str, Any]:
    run_snapshot, _ = snapshot_runs_and_queue(lock, runs, [])
    return lookup_reports_for_runs(
        ticker,
        run_snapshot,
        analysis_date=analysis_date,
        limit=limit,
        build_report_lookup_results_fn=build_report_lookup_results,
        ticker_aliases_fn=ticker_aliases,
        manifest_for_run_fn=manifest_for_run_fn,
        structured_report_for_run_fn=structured_report_for_run_fn,
    )
