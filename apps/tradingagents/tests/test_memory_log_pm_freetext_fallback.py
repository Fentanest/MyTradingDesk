"""Portfolio-manager freetext decision-output fallback regression."""

from unittest.mock import MagicMock

from tradingagents.agents.managers.portfolio_manager import create_portfolio_manager

from .memory_log_pm_state_support import _make_pm_state


def test_pm_falls_back_to_freetext_when_structured_unavailable():
    """Providers without structured output still return plain prose safely."""
    plain_response = "**Rating**: Sell\n\nExit ahead of guidance."
    llm = MagicMock()
    llm.with_structured_output.side_effect = NotImplementedError("provider unsupported")
    llm.invoke.return_value = MagicMock(content=plain_response)
    pm_node = create_portfolio_manager(llm)
    result = pm_node(_make_pm_state())
    assert result["final_trade_decision"] == plain_response
