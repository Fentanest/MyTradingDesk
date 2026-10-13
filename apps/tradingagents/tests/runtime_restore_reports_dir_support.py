from __future__ import annotations

from pathlib import Path


def build_completed_saved_report_dir(
    results_root: Path,
    *,
    ticker: str,
    analysis_date: str,
    run_id: str = "run-1",
) -> Path:
    run_dir = results_root / "by_date" / analysis_date / ticker / run_id
    saved_report_dir = run_dir / "saved_report"
    saved_report_dir.mkdir(parents=True, exist_ok=True)
    return run_dir
