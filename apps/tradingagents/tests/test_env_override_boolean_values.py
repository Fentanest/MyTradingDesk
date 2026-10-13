"""Tests for TRADINGAGENTS_* boolean coercion onto DEFAULT_CONFIG."""

from __future__ import annotations

import pytest

from .env_override_test_support import reload_default_config_with_env


@pytest.mark.parametrize(
    "raw,expected",
    [
        ("true", True),
        ("True", True),
        ("1", True),
        ("yes", True),
        ("on", True),
        ("false", False),
        ("False", False),
        ("0", False),
        ("no", False),
        ("off", False),
    ],
)
def test_bool_coercion(monkeypatch, raw, expected):
    dc = reload_default_config_with_env(monkeypatch, TRADINGAGENTS_CHECKPOINT_ENABLED=raw)
    assert dc.DEFAULT_CONFIG["checkpoint_enabled"] is expected
