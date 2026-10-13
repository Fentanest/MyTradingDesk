"""Tests for empty TRADINGAGENTS_* env values preserving defaults."""

from __future__ import annotations

from .env_override_test_support import reload_default_config_with_env


def test_empty_env_value_is_passthrough(monkeypatch):
    dc = reload_default_config_with_env(
        monkeypatch,
        TRADINGAGENTS_LLM_PROVIDER="",
        TRADINGAGENTS_MAX_DEBATE_ROUNDS="",
    )
    assert dc.DEFAULT_CONFIG["llm_provider"] == "openai"
    assert dc.DEFAULT_CONFIG["max_debate_rounds"] == 1
