"""Tests for Anthropic Mythos preview effort forwarding."""

from __future__ import annotations

import pytest

from tradingagents.llm_clients import anthropic_client as mod

from .anthropic_effort_test_support import capture_kwargs


@pytest.mark.unit
def test_mythos_preview_receives_effort(monkeypatch):
    captured = capture_kwargs(monkeypatch)
    mod.AnthropicClient(
        model="claude-mythos-preview",
        effort="medium",
        api_key="x",
    ).get_llm()
    assert captured["kwargs"]["effort"] == "medium"
