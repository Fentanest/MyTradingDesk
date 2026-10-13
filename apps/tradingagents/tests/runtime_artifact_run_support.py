from __future__ import annotations

from tradingagents.default_config import DEFAULT_CONFIG
from tradingagents.web.runtime import AnalysisRun, TradingAgentsWebManager


def build_runtime_artifact_run(tmp_path, monkeypatch):
    results_root = tmp_path / "logs"
    monkeypatch.setitem(DEFAULT_CONFIG, "results_dir", str(results_root))
    monkeypatch.setattr(TradingAgentsWebManager, "_worker_loop", lambda self: None)

    manager = TradingAgentsWebManager()
    run = AnalysisRun(
        run_id="run-1",
        request={"ticker": "NVDA", "analysis_date": "2026-05-26", "asset_type": "stock"},
        ticker="NVDA",
        selected_analysts=["market", "news"],
        status="running",
        result_dir=str(results_root / "by_date" / "2026-05-26" / "NVDA" / "run-1"),
    )
    manager._initialize_run_state(run)
    return run, results_root
