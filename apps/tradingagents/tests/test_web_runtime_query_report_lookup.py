from __future__ import annotations

from tradingagents.web.runtime import AnalysisRun
from tradingagents.web.runtime_query_api import lookup_reports_for_runs


def test_runtime_query_api_lookup_delegates_completed_run_report_lookup():
    run = AnalysisRun(
        run_id="run-1",
        request={"ticker": "NVDA", "analysis_date": "2026-05-26"},
        status="completed",
        ticker="NVDA",
    )

    payload = lookup_reports_for_runs(
        "nvda",
        [run],
        analysis_date="2026-05-26",
        limit=3,
        ticker_aliases_fn=lambda ticker: [ticker.upper()],
        build_report_lookup_results_fn=lambda ticker, runs, **kwargs: {
            "ticker": ticker,
            "run_ids": [item.run_id for item in runs],
            "analysis_date": kwargs["analysis_date"],
            "limit": kwargs["limit"],
            "manifest": kwargs["manifest_for_run_fn"](run),
            "structured": kwargs["structured_report_for_run_fn"](run),
        },
        manifest_for_run_fn=lambda candidate: {
            "ticker": candidate.ticker,
            "kind": "manifest",
        },
        structured_report_for_run_fn=lambda candidate: {
            "ticker": candidate.ticker,
            "kind": "structured",
        },
    )

    assert payload == {
        "ticker": "nvda",
        "run_ids": ["run-1"],
        "analysis_date": "2026-05-26",
        "limit": 3,
        "manifest": {"ticker": "NVDA", "kind": "manifest"},
        "structured": {"ticker": "NVDA", "kind": "structured"},
    }
