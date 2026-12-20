"""Tests for empty TRADINGAGENTS_* env values preserving defaults."""

from __future__ import annotations

import os

from .env_override_test_support import reload_default_config_with_env


def test_empty_env_value_is_passthrough(monkeypatch):
    dc = reload_default_config_with_env(
        monkeypatch,
        TRADINGAGENTS_LLM_PROVIDER="",
        TRADINGAGENTS_MAX_DEBATE_ROUNDS="",
    )
    assert dc.DEFAULT_CONFIG["llm_provider"] == "openai"
    assert dc.DEFAULT_CONFIG["max_debate_rounds"] == 1


def test_empty_path_value_keeps_the_default_path(monkeypatch):
    """Path variables left blank keep their default path."""
    dc = reload_default_config_with_env(
        monkeypatch,
        TRADINGAGENTS_DATA_ROOT="",
        TRADINGAGENTS_RESULTS_DIR="",
        TRADINGAGENTS_CACHE_DIR="",
        TRADINGAGENTS_MEMORY_LOG_PATH="",
    )
    home = dc._TRADINGAGENTS_HOME
    assert dc.DEFAULT_CONFIG["results_dir"] == os.path.join(home, "logs")
    assert dc.DEFAULT_CONFIG["data_cache_dir"] == os.path.join(home, "cache")
    assert dc.DEFAULT_CONFIG["memory_log_path"] == os.path.join(home, "memory", "trading_memory.md")
