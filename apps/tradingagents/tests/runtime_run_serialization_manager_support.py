"""Shared manager wiring for runtime run-serialization regression slices."""

from __future__ import annotations

from tradingagents.default_config import DEFAULT_CONFIG
from tradingagents.web.runtime import TradingAgentsWebManager


def build_runtime_run_serialization_manager(tmp_path, monkeypatch):
    results_root = tmp_path / "logs"
    monkeypatch.setitem(DEFAULT_CONFIG, "results_dir", str(results_root))
    monkeypatch.setattr(TradingAgentsWebManager, "_worker_loop", lambda self: None)
    return TradingAgentsWebManager()
