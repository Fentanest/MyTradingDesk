from __future__ import annotations

from tradingagents.default_config import DEFAULT_CONFIG
from tradingagents.web.runtime import AnalysisRun, TradingAgentsWebManager


def build_runtime_manager_with_results_root(tmp_path, monkeypatch):
    results_root = tmp_path / "logs"
    monkeypatch.setitem(DEFAULT_CONFIG, "results_dir", str(results_root))
    monkeypatch.setattr(TradingAgentsWebManager, "_worker_loop", lambda self: None)
    return TradingAgentsWebManager(), results_root


def build_runtime_manager_factory(tmp_path, monkeypatch):
    results_root = tmp_path / "logs"
    monkeypatch.setitem(DEFAULT_CONFIG, "results_dir", str(results_root))
    monkeypatch.setattr(TradingAgentsWebManager, "_worker_loop", lambda self: None)
    return results_root, TradingAgentsWebManager


def build_runtime_manager_with_run(
    tmp_path,
    monkeypatch,
    *,
    selected_analysts=("market",),
    status=None,
    initialize_storage=False,
):
    manager, _results_root = build_runtime_manager_with_results_root(tmp_path, monkeypatch)
    run_kwargs = {
        "run_id": "run-1",
        "request": {"ticker": "NVDA", "analysis_date": "2026-05-26"},
        "ticker": "NVDA",
        "selected_analysts": list(selected_analysts),
    }
    if status is not None:
        run_kwargs["status"] = status
    run = AnalysisRun(**run_kwargs)
    manager._initialize_run_state(run)
    if initialize_storage:
        manager._initialize_run_storage(run)
    return manager, run
