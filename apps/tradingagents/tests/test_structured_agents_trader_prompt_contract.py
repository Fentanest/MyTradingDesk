"""Tests for structured Trader prompt contract."""

import pytest

from tradingagents.agents.trader.trader import create_trader

from .structured_agents_trader_test_support import make_trader_state, structured_trader_llm


@pytest.mark.unit
class TestTraderStructuredPromptContract:
    def test_prompt_includes_investment_plan(self):
        captured = {}
        llm = structured_trader_llm(captured)
        trader = create_trader(llm)
        trader(make_trader_state())
        prompt = captured["prompt"]
        assert any("Proposed Investment Plan" in message["content"] for message in prompt)
