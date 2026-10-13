"""Tests for unknown TRADINGAGENTS_* overrides that should be ignored."""

from __future__ import annotations

from .env_override_test_support import reload_default_config_with_env


def test_unknown_env_var_is_ignored(monkeypatch):
    dc = reload_default_config_with_env(
        monkeypatch,
        TRADINGAGENTS_NONEXISTENT_KEY="oops",
    )
    assert "nonexistent_key" not in dc.DEFAULT_CONFIG
