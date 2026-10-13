"""A5-07 / F3 / P6: the Trader's prompt must actually contain its stated evidence.

The prompt told the trader to "anchor your reasoning in the analysts' reports"
and asserted the plan already carried the technical / macro / sentiment work,
but ``trader_node`` passed only ``investment_plan``. This seat writes
``entry_price`` and ``stop_loss``, which are the numbers
``structured_trade_plan.json`` and the ENTRY_SIGNAL variable carry, so it now
receives the same four reports the risk debaters already get — and the
instructions describe exactly that input.
"""

from __future__ import annotations

import pytest

from tradingagents.agents.trader.trader import create_trader

from .debate_prompt_audit_test_support import (
    FUNDAMENTALS_REPORT,
    MARKET_REPORT,
    NEWS_REPORT,
    SENTIMENT_REPORT,
)
from .execution_agents_prompt_audit_test_support import make_trader_state, trader_llm


def _messages(**kwargs):
    captured = {}
    create_trader(trader_llm(captured))(make_trader_state(**kwargs))
    return "\n".join(message["content"] for message in captured["prompt"])


@pytest.mark.unit
def test_all_four_analyst_reports_reach_the_trader():
    joined = _messages()

    for body in (MARKET_REPORT, SENTIMENT_REPORT, NEWS_REPORT, FUNDAMENTALS_REPORT):
        assert body in joined


@pytest.mark.unit
def test_research_plan_is_still_present():
    assert "Proposed Investment Plan" in _messages()


@pytest.mark.unit
def test_entry_and_stop_are_mandatory_for_a_directional_action():
    joined = _messages()

    assert "Entry price and stop-loss are mandatory whenever the action is Buy or Sell" in joined
    assert "must be levels the reports or the plan actually state" in joined


@pytest.mark.unit
def test_stop_must_match_the_proposed_entry_not_the_widest_level():
    joined = _messages()

    assert "more than one invalidation level" in joined
    assert "rather than the widest one" in joined
    assert "name the level you chose in your reasoning" in joined


@pytest.mark.unit
def test_no_claim_of_evidence_the_prompt_does_not_carry():
    joined = _messages()

    assert "This plan incorporates" not in joined
    assert "are your only evidence" in joined
    assert "you have no live market access" in joined


@pytest.mark.unit
def test_prompt_still_builds_when_reports_are_absent_from_the_state():
    captured = {}
    state = make_trader_state()
    for key in ("market_report", "sentiment_report", "news_report", "fundamentals_report"):
        state.pop(key)

    create_trader(trader_llm(captured))(state)

    assert any("Proposed Investment Plan" in m["content"] for m in captured["prompt"])
