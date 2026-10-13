from __future__ import annotations

from tradingagents.web.runtime_execution import finalize_completed_run
from tradingagents.web.runtime_sections import rebuild_grouped_sections, refresh_report_views


def finalize_completed_runtime_run(tmp_path, run, final_state):
    finalize_completed_run(
        run,
        final_state,
        signal="BUY",
        wall_time_summary="wall time",
        report_file=tmp_path / "report.md",
        report_docx_file=tmp_path / "report.docx",
        structured_report_file=tmp_path / "structured.json",
        section_docx_files={"market_report": tmp_path / "market.docx"},
        final_state_log_file=tmp_path / "final_state_summary.json",
        rebuild_grouped_sections_fn=rebuild_grouped_sections,
        refresh_report_views_fn=refresh_report_views,
    )
