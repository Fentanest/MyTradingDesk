"""Tests for structured Trader markdown output."""

import pytest

from tradingagents.agents.schemas import TraderAction, TraderProposal
from tradingagents.agents.trader.trader import create_trader

from .structured_agents_trader_test_support import make_trader_state, structured_trader_llm


@pytest.mark.unit
class TestTraderStructuredMarkdown:
    def test_structured_path_produces_rendered_markdown(self):
        captured = {}
        proposal = TraderProposal(
            action=TraderAction.BUY,
            reasoning="AI capex cycle intact; institutional flows constructive.",
            entry_price=189.5,
            stop_loss=178.0,
            position_sizing="6% of portfolio",
        )
        llm = structured_trader_llm(captured, proposal)
        trader = create_trader(llm)
        result = trader(make_trader_state())
        plan = result["trader_investment_plan"]
        assert "**Action**: Buy" in plan
        assert "**Entry Price**: 189.5" in plan
        assert "FINAL TRANSACTION PROPOSAL: **BUY**" in plan
        assert plan in result["messages"][0].content
