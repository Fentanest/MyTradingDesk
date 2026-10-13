from __future__ import annotations

from tradingagents.default_config import DEFAULT_CONFIG
from tradingagents.web.runtime import TradingAgentsWebManager


def test_runtime_manager_has_no_request_credential_mutator(tmp_path, monkeypatch):
    results_root = tmp_path / "logs"
    monkeypatch.setitem(DEFAULT_CONFIG, "results_dir", str(results_root))
    monkeypatch.setattr(TradingAgentsWebManager, "_worker_loop", lambda self: None)
    manager = TradingAgentsWebManager()
    assert not hasattr(manager, "_persist_runtime_env")
    assert not hasattr(manager, "_set_env_value")
