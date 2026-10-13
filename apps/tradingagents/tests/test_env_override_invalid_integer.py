"""Tests for invalid integer TRADINGAGENTS_* overrides."""

from __future__ import annotations

import importlib

import pytest

import tradingagents.default_config as default_config_module


def test_invalid_int_raises(monkeypatch):
    monkeypatch.setenv("TRADINGAGENTS_MAX_DEBATE_ROUNDS", "not-a-number")
    with pytest.raises(ValueError, match="TRADINGAGENTS_MAX_DEBATE_ROUNDS"):
        importlib.reload(default_config_module)
    monkeypatch.delenv("TRADINGAGENTS_MAX_DEBATE_ROUNDS", raising=False)
    importlib.reload(default_config_module)
