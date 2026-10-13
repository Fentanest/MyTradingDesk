from __future__ import annotations

from pathlib import Path
from typing import Any, Callable, Dict, List, Type


def load_persisted_runs(
    *,
    results_root: str,
    limit: int,
    analysis_run_cls: Type[Any],
    discover_runtime_snapshot_paths_fn: Callable[..., list[Path]],
    build_snapshot_restore_seed_fn: Callable[[Path], Any],
    rebuild_grouped_sections_fn: Callable[[Any], None],
    reconstruct_individual_reports_from_grouped_fn: Callable[[Dict[str, Any]], Dict[str, str]],
    persist_run_snapshot_fn: Callable[[Any], None],
    prepare_run_for_restart_fn: Callable[[Any], None],
    discover_legacy_summary_paths_fn: Callable[..., list[Path]],
    build_legacy_summary_restore_seed_fn: Callable[..., Any],
    refresh_report_views_fn: Callable[[Any], None],
) -> tuple[Dict[str, Any], List[Any]]:
    base_dir = Path(results_root) / "by_date"
    if not base_dir.exists():
        return {}, []

    restored_runs: Dict[str, Any] = {}
    pending_requeue: List[Any] = []

    snapshot_paths = discover_runtime_snapshot_paths_fn(base_dir, limit=limit)
    restored_run_ids: set[str] = set()

    for snapshot_path in snapshot_paths:
        seed = build_snapshot_restore_seed_fn(snapshot_path)
        if seed is None:
            continue

        run = analysis_run_cls(**seed.run_kwargs)
        if not run.agent_reports and seed.summary_individual_report_sections:
            run.agent_reports = {
                key: value or ""
                for key, value in seed.summary_individual_report_sections.items()
            }
        if not run.agent_reports:
            run.agent_reports = reconstruct_individual_reports_from_grouped_fn(run.report_sections)
        rebuild_grouped_sections_fn(run)
        if not seed.had_payload_individual_report_sections and run.agent_reports:
            persist_run_snapshot_fn(run)

        if seed.original_status in {"queued", "running"}:
            prepare_run_for_restart_fn(run, original_status=seed.original_status)
            pending_requeue.append(run)

        restored_runs[run.run_id] = run
        restored_run_ids.add(run.run_id)

    legacy_summary_paths = discover_legacy_summary_paths_fn(
        base_dir,
        restored_run_ids=restored_run_ids,
        limit=limit,
    )

    for summary_path in legacy_summary_paths:
        seed = build_legacy_summary_restore_seed_fn(
            summary_path,
            results_dir=results_root,
        )
        if seed is None:
            continue

        run = analysis_run_cls(**seed.run_kwargs)
        if run.run_id in restored_run_ids:
            continue

        run.agent_reports = reconstruct_individual_reports_from_grouped_fn(run.report_sections)
        refresh_report_views_fn(run)
        restored_runs[run.run_id] = run
        restored_run_ids.add(run.run_id)

    return restored_runs, pending_requeue
