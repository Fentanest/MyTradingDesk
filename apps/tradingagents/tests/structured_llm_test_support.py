"""Shared structured-output LLM doubles for tradingagents tests."""

from __future__ import annotations

from unittest.mock import MagicMock


def structured_llm(captured: dict, value):
    """Build a MagicMock LLM whose structured binding records the prompt."""
    structured = MagicMock()
    structured.invoke.side_effect = lambda prompt: (
        captured.__setitem__("prompt", prompt) or value
    )
    llm = MagicMock()
    llm.with_structured_output.return_value = structured
    return llm
