"""Pure query composition for runtime summaries and selected-run details.

Collection and detail serializers are separate by contract. A flag on one
shared serializer was rejected because it had already allowed report content
and HTML conversion to leak into the 15-second collection poll.
"""

from __future__ import annotations

from typing import Any, Callable, Dict, Iterable, Mapping, Optional


def build_run_list_payloads(
    runs: Iterable[Any],
    queue_snapshot: list[str],
    *,
    serialize_run_summary_fn: Callable[..., Dict[str, Any]],
) -> list[Dict[str, Any]]:
    ordered_runs = sorted(runs, key=lambda item: item.created_at or "", reverse=True)
    return [serialize_run_summary_fn(run, queue_snapshot) for run in ordered_runs]


def build_run_detail_payload(
    run_id: str,
    runs: Mapping[str, Any],
    queue_snapshot: list[str],
    *,
    serialize_run_fn: Callable[..., Dict[str, Any]],
) -> Dict[str, Any]:
    run = runs.get(run_id)
    if run is None:
        raise KeyError(run_id)
    return serialize_run_fn(run, queue_snapshot, include_logs=True)


def resolve_optional_run_value(
    run_id: str,
    runs: Mapping[str, Any],
    *,
    resolver_fn: Callable[[Any], Any],
) -> Any:
    run = runs.get(run_id)
    if not run:
        return None
    return resolver_fn(run)


def lookup_reports_for_runs(
    ticker: str,
    runs: list[Any],
    *,
    analysis_date: Optional[str],
    limit: int,
    ticker_aliases_fn: Callable[[str], list[str]],
    build_report_lookup_results_fn: Callable[..., Dict[str, Any]],
    manifest_for_run_fn: Callable[[Any], Dict[str, Any]],
    structured_report_for_run_fn: Callable[[Any], Optional[Dict[str, Any]]],
) -> Dict[str, Any]:
    return build_report_lookup_results_fn(
        ticker,
        runs,
        analysis_date=analysis_date,
        limit=limit,
        ticker_aliases_fn=ticker_aliases_fn,
        manifest_for_run_fn=manifest_for_run_fn,
        structured_report_for_run_fn=structured_report_for_run_fn,
    )
