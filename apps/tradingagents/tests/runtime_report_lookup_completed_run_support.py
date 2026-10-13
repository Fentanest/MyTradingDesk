from __future__ import annotations

from tradingagents.web.runtime import AnalysisRun

from .runtime_report_lookup_artifact_support import build_report_lookup_artifacts


def build_completed_report_lookup_run(tmp_path):
    complete_report, complete_docx = build_report_lookup_artifacts(tmp_path)
    return AnalysisRun(
        run_id="run-1",
        request={"ticker": "NVDA", "analysis_date": "2026-05-26"},
        ticker="NVDA",
        status="completed",
        created_at="2026-05-26T12:00:00",
        completed_at="2026-05-26T12:30:00",
        market_profile="us",
        signal="BUY",
        report_file=str(complete_report),
        report_docx_file=str(complete_docx),
    )
