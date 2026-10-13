from __future__ import annotations

from pathlib import Path


def write_completed_saved_report_markdown(run_dir: Path, analysis_date: str) -> None:
    saved_report_dir = run_dir / "saved_report"
    report_path = saved_report_dir / f"{analysis_date.replace('-', '')}_120000_complete_report.md"
    report_path.write_text("# report", encoding="utf-8")
