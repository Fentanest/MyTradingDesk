"""Tests for Anthropic current allowlisted effort forwarding."""

from __future__ import annotations

import pytest

from tradingagents.llm_clients import anthropic_client as mod

from .anthropic_effort_test_support import capture_kwargs


@pytest.mark.unit
@pytest.mark.parametrize(
    "model",
    [
        "claude-opus-4-5",
        "claude-opus-4-6",
        "claude-opus-4-7",
        "claude-opus-4-8",
        "claude-sonnet-4-6",
        "claude-sonnet-5",
        "claude-fable-5",
    ],
)
def test_current_opus_and_sonnet_receive_effort(monkeypatch, model):
    captured = capture_kwargs(monkeypatch)
    mod.AnthropicClient(model=model, effort="high", api_key="x").get_llm()
    assert captured["kwargs"]["effort"] == "high"


@pytest.mark.unit
@pytest.mark.parametrize("model", ["claude-sonnet-4-5", "claude-haiku-4-5"])
def test_models_without_effort_support_drop_the_kwarg(monkeypatch, model):
    """Upstream #831: Sonnet 4.5 and every Haiku 400 on the effort parameter.

    The fork previously allowlisted Sonnet 4.5; upstream v0.3.1 narrowed the
    gate to a per-family minimum (opus 4.5+, sonnet 4.6+, fable 5+).
    """
    captured = capture_kwargs(monkeypatch)
    mod.AnthropicClient(model=model, effort="high", api_key="x").get_llm()
    assert "effort" not in captured["kwargs"]
