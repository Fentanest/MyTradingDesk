from __future__ import annotations

from tradingagents.web.runtime import AnalysisRun


def build_runtime_query_new_run():
    return AnalysisRun(
        run_id="run-new",
        request={"ticker": "NVDA", "analysis_date": "2026-05-26"},
        created_at="2026-05-26T09:00:00",
        ticker="NVDA",
    )
