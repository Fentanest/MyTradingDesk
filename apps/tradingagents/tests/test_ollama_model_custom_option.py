"""Tests for Ollama custom-model catalog entries."""

from __future__ import annotations


def test_ollama_offers_custom_model_id():
    """Ollama users with custom-pulled models can pick 'Custom model ID'."""
    from tradingagents.llm_clients.model_catalog import get_model_options

    for mode in ("quick", "deep"):
        entries = get_model_options("ollama", mode)
        values = [value for _, value in entries]
        assert "custom" in values, f"Ollama {mode!r} missing 'custom' option: {entries}"
        assert values[-1] == "custom", f"'custom' should be last entry: {values}"
