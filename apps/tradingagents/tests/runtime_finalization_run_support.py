from __future__ import annotations

from tradingagents.web.runtime import AnalysisRun

from .runtime_results_root_manager_support import (
    build_runtime_manager_with_results_root,
)


def build_runtime_finalization_run(tmp_path, monkeypatch):
    manager, _ = build_runtime_manager_with_results_root(tmp_path, monkeypatch)
    run = AnalysisRun(
        run_id="run-1",
        request={"ticker": "NVDA", "analysis_date": "2026-05-26"},
        ticker="NVDA",
        selected_analysts=["market", "news"],
        status="running",
    )
    manager._initialize_run_state(run)
    return run
