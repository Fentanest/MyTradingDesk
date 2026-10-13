from __future__ import annotations

from tradingagents.default_config import DEFAULT_CONFIG
from tradingagents.web.runtime import TradingAgentsWebManager


def test_submit_run_uses_runtime_config_default_backend_for_ollama(tmp_path, monkeypatch):
    results_root = tmp_path / "logs"
    monkeypatch.setitem(DEFAULT_CONFIG, "results_dir", str(results_root))
    monkeypatch.setenv("OLLAMA_BASE_URL", "http://remote-ollama:11434/v1")
    monkeypatch.setattr(TradingAgentsWebManager, "_worker_loop", lambda self: None)

    manager = TradingAgentsWebManager()
    run_id = manager.submit_run(
        {
            "ticker": "NVDA",
            "llm_provider": "ollama",
            "quick_model": "qwen3:8b",
            "deep_model": "qwen3:32b",
        }
    )

    run = manager.get_run(run_id)
    assert run["request"]["backend_url"] == "http://remote-ollama:11434/v1"
