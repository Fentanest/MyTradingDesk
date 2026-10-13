from __future__ import annotations

from pathlib import Path


def build_runtime_saved_report_dir(results_root: Path) -> Path:
    run_dir = results_root / "by_date" / "2026-05-26" / "NVDA" / "run-1"
    saved_report_dir = run_dir / "saved_report"
    saved_report_dir.mkdir(parents=True, exist_ok=True)
    return run_dir
