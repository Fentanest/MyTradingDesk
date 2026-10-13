"""Reflector LLM-output passthrough regression tests."""

from unittest.mock import MagicMock

from tradingagents.graph.reflection import Reflector

from .memory_log_storage_support import DECISION_BUY


def test_reflect_on_final_decision_returns_llm_output():
    mock_llm = MagicMock()
    mock_llm.invoke.return_value.content = "Directionally correct. Thesis confirmed."
    reflector = Reflector(mock_llm)

    result = reflector.reflect_on_final_decision(
        final_decision=DECISION_BUY,
        raw_return=0.042,
        alpha_return=0.021,
    )

    assert result == "Directionally correct. Thesis confirmed."
    mock_llm.invoke.assert_called_once()
