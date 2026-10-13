from __future__ import annotations

import threading

from tradingagents.web.runtime import AnalysisRun
from tradingagents.web.runtime_read_service import lookup_runtime_reports


def test_runtime_read_service_looks_up_completed_reports_by_alias():
    run_old = AnalysisRun(
        run_id="run-old",
        request={"ticker": "AAPL", "analysis_date": "2026-05-25"},
        created_at="2026-05-25T09:00:00",
        ticker="AAPL",
    )
    run_new = AnalysisRun(
        run_id="run-new",
        request={"ticker": "NVDA", "analysis_date": "2026-05-26"},
        created_at="2026-05-26T09:00:00",
        status="completed",
        ticker="NVDA",
        market_profile="us",
    )

    result = lookup_runtime_reports(
        "nvda",
        threading.Lock(),
        {"run-old": run_old, "run-new": run_new},
        analysis_date="2026-05-26",
        limit=3,
        manifest_for_run_fn=lambda candidate: {"ticker": candidate.ticker, "ticker_aliases": ["NVDA"]},
        structured_report_for_run_fn=lambda candidate: {"ticker": candidate.ticker, "trade_plan": {"signal": "BUY"}},
    )

    assert result["count"] == 1
    assert result["items"][0]["run_id"] == "run-new"
