"""Reflector return-prompt regression tests."""

from unittest.mock import MagicMock

from tradingagents.graph.reflection import Reflector

from .memory_log_storage_support import DECISION_SELL


def test_reflect_on_final_decision_includes_returns_in_prompt():
    """Return figures are present in the human message sent to the LLM."""
    mock_llm = MagicMock()
    mock_llm.invoke.return_value.content = "Incorrect call."
    reflector = Reflector(mock_llm)

    reflector.reflect_on_final_decision(
        final_decision=DECISION_SELL,
        raw_return=-0.08,
        alpha_return=-0.05,
    )

    messages = mock_llm.invoke.call_args[0][0]
    human_content = next(content for role, content in messages if role == "human")
    assert "-8.0%" in human_content
    assert "-5.0%" in human_content
    assert "Exit position immediately." in human_content
