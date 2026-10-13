from __future__ import annotations

from tradingagents.default_config import DEFAULT_CONFIG
from tradingagents.web.runtime import AnalysisRun, TradingAgentsWebManager


def build_runtime_chunk_event_manager(tmp_path, monkeypatch):
    results_root = tmp_path / "logs"
    monkeypatch.setitem(DEFAULT_CONFIG, "results_dir", str(results_root))
    monkeypatch.setattr(TradingAgentsWebManager, "_worker_loop", lambda self: None)

    manager = TradingAgentsWebManager()
    run = AnalysisRun(
        run_id="run-1",
        request={"ticker": "NVDA", "analysis_date": "2026-05-26"},
        status="running",
        ticker="NVDA",
        selected_analysts=["market"],
    )
    manager._initialize_run_state(run)
    manager._initialize_run_storage(run)
    return manager, run
