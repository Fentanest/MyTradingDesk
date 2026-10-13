from __future__ import annotations

from tradingagents.web.runtime import AnalysisRun


def make_runtime_prepare_run() -> AnalysisRun:
    return AnalysisRun(
        run_id="run-1",
        request={},
        ticker="005930.KS",
        asset_type="stock",
        selected_analysts=["market", "news"],
    )
