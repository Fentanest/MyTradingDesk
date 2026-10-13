"""Tests for Anthropic Haiku effort-parameter blocking."""

from __future__ import annotations

import pytest

from tradingagents.llm_clients import anthropic_client as mod

from .anthropic_effort_test_support import capture_kwargs


@pytest.mark.unit
@pytest.mark.parametrize(
    "model",
    ["claude-haiku-4-5", "claude-haiku-5-0", "claude-haiku-4-7-preview"],
)
def test_haiku_does_not_receive_effort(monkeypatch, model):
    captured = capture_kwargs(monkeypatch)
    mod.AnthropicClient(model=model, effort="medium", api_key="x").get_llm()
    assert "effort" not in captured["kwargs"]
