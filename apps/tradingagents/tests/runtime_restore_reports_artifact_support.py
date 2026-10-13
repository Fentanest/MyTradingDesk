from __future__ import annotations

from pathlib import Path

from .runtime_restore_reports_dir_support import build_completed_saved_report_dir
from .runtime_restore_reports_markdown_support import (
    write_completed_saved_report_markdown,
)


def seed_completed_saved_report(
    results_root: Path,
    *,
    ticker: str,
    analysis_date: str,
    run_id: str = "run-1",
) -> Path:
    run_dir = build_completed_saved_report_dir(
        results_root,
        ticker=ticker,
        analysis_date=analysis_date,
        run_id=run_id,
    )
    write_completed_saved_report_markdown(run_dir, analysis_date)
    return run_dir
