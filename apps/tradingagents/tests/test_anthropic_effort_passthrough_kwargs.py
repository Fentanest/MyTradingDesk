"""Tests for Anthropic blocked-model passthrough safety."""

from __future__ import annotations

import pytest

from tradingagents.llm_clients import anthropic_client as mod

from .anthropic_effort_test_support import capture_kwargs


@pytest.mark.unit
def test_other_kwargs_still_forwarded_when_effort_skipped(monkeypatch):
    """Skipping effort must not break other passthrough kwargs."""
    captured = capture_kwargs(monkeypatch)
    mod.AnthropicClient(
        model="claude-haiku-4-5",
        effort="medium",
        api_key="placeholder",
        max_tokens=1024,
        timeout=30,
    ).get_llm()
    assert captured["kwargs"]["api_key"] == "placeholder"
    assert captured["kwargs"]["max_tokens"] == 1024
    assert captured["kwargs"]["timeout"] == 30
    assert "effort" not in captured["kwargs"]
