from __future__ import annotations

from tradingagents.web.runtime import AnalysisRun


def build_analysis_run() -> AnalysisRun:
    return AnalysisRun(
        run_id="run-1",
        request={"ticker": "NVDA", "analysis_date": "2026-05-26", "asset_type": "stock"},
        ticker="NVDA",
        selected_analysts=["market"],
    )
