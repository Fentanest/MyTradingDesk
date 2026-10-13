from __future__ import annotations

from tradingagents.web.runtime import AnalysisRun


def build_running_report_lookup_run():
    return AnalysisRun(
        run_id="run-2",
        request={"ticker": "TSLA", "analysis_date": "2026-05-27"},
        ticker="TSLA",
        status="running",
        created_at="2026-05-27T09:00:00",
    )
