"""Tests for built-in DEFAULT_CONFIG values without env overrides."""

from __future__ import annotations

from .env_override_test_support import reload_default_config_with_env


def test_no_env_uses_built_in_defaults(monkeypatch):
    dc = reload_default_config_with_env(monkeypatch)
    assert dc.DEFAULT_CONFIG["llm_provider"] == "openai"
    assert dc.DEFAULT_CONFIG["deep_think_llm"] == "gpt-5.6"
    assert dc.DEFAULT_CONFIG["quick_think_llm"] == "gpt-5.6-luna"
    assert dc.DEFAULT_CONFIG["backend_url"] is None
    assert dc.DEFAULT_CONFIG["max_debate_rounds"] == 1
    assert dc.DEFAULT_CONFIG["checkpoint_enabled"] is False
