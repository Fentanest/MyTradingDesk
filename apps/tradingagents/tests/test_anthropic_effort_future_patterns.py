"""Tests for Anthropic forward-compatible effort forwarding."""

from __future__ import annotations

import pytest

from tradingagents.llm_clients import anthropic_client as mod

from .anthropic_effort_test_support import capture_kwargs


@pytest.mark.unit
@pytest.mark.parametrize(
    "model",
    ["claude-opus-5-0", "claude-opus-4-8", "claude-sonnet-5-0"],
)
def test_future_opus_sonnet_inherit_effort_via_pattern(monkeypatch, model):
    """Forward-compatible support should not require a code change."""
    captured = capture_kwargs(monkeypatch)
    mod.AnthropicClient(model=model, effort="low", api_key="x").get_llm()
    assert captured["kwargs"]["effort"] == "low"
