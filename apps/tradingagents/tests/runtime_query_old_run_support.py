from __future__ import annotations

from tradingagents.web.runtime import AnalysisRun


def build_runtime_query_old_run():
    return AnalysisRun(
        run_id="run-old",
        request={"ticker": "AAPL", "analysis_date": "2026-05-25"},
        created_at="2026-05-25T09:00:00",
        ticker="AAPL",
    )
