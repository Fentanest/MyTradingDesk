"""Tests for the Trader free-text fallback path."""

from unittest.mock import MagicMock

import pytest

from tradingagents.agents.trader.trader import create_trader

from .structured_agents_trader_test_support import make_trader_state


@pytest.mark.unit
class TestTraderFallback:
    def test_falls_back_to_freetext_when_structured_unavailable(self):
        plain_response = (
            "**Action**: Sell\n\nGuidance cut hits margins.\n\n"
            "FINAL TRANSACTION PROPOSAL: **SELL**"
        )
        llm = MagicMock()
        llm.with_structured_output.side_effect = NotImplementedError("provider unsupported")
        llm.invoke.return_value = MagicMock(content=plain_response)
        trader = create_trader(llm)
        result = trader(make_trader_state())
        assert result["trader_investment_plan"] == plain_response
