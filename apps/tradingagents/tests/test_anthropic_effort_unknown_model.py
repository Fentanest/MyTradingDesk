"""Tests for Anthropic unknown-model conservative effort blocking."""

from __future__ import annotations

import pytest

from tradingagents.llm_clients import anthropic_client as mod

from .anthropic_effort_test_support import capture_kwargs


@pytest.mark.unit
def test_unknown_anthropic_model_does_not_receive_effort(monkeypatch):
    """Default is conservative to avoid 400s from unsupported models."""
    captured = capture_kwargs(monkeypatch)
    mod.AnthropicClient(
        model="claude-experimental-x",
        effort="medium",
        api_key="x",
    ).get_llm()
    assert "effort" not in captured["kwargs"]
