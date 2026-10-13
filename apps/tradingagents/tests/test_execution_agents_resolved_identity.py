"""A5-10: RM / PM / Trader must reuse the run's resolved instrument identity.

The researchers and the three risk seats read ``instrument_context`` off the
state, which carries the yfinance-resolved ``Resolved identity: Company: …``
anchor added for #814. The three agents that write executable orders instead
rebuilt a ticker-only context with ``build_instrument_context(...)`` and no
``identity`` argument, so the anti-hallucination anchor was missing from
exactly the seats whose output becomes an order.
"""

from __future__ import annotations

import pytest

from tradingagents.agents.managers.portfolio_manager import create_portfolio_manager
from tradingagents.agents.managers.research_manager import create_research_manager
from tradingagents.agents.trader.trader import create_trader

from .execution_agents_prompt_audit_test_support import (
    RESOLVED_CONTEXT,
    make_portfolio_manager_state,
    make_research_manager_state,
    make_trader_state,
    portfolio_manager_llm,
    research_manager_llm,
    trader_llm,
)


def _research_manager_prompt(**kwargs) -> str:
    captured = {}
    create_research_manager(research_manager_llm(captured))(
        make_research_manager_state(**kwargs)
    )
    return captured["prompt"]


def _portfolio_manager_prompt(**kwargs) -> str:
    captured = {}
    create_portfolio_manager(portfolio_manager_llm(captured))(
        make_portfolio_manager_state(**kwargs)
    )
    return captured["prompt"]


def _trader_prompt(**kwargs) -> str:
    captured = {}
    create_trader(trader_llm(captured))(make_trader_state(**kwargs))
    return "\n".join(message["content"] for message in captured["prompt"])


RENDERERS = {
    "research_manager": _research_manager_prompt,
    "portfolio_manager": _portfolio_manager_prompt,
    "trader": _trader_prompt,
}


@pytest.mark.unit
@pytest.mark.parametrize("agent", sorted(RENDERERS))
def test_resolved_identity_anchor_reaches_the_order_writing_agents(agent):
    prompt = RENDERERS[agent](instrument_context=RESOLVED_CONTEXT)

    assert RESOLVED_CONTEXT in prompt


@pytest.mark.unit
@pytest.mark.parametrize("agent", sorted(RENDERERS))
def test_falls_back_to_ticker_only_context_without_a_network_lookup(agent):
    """States built programmatically (tests, resumes) must still render."""
    prompt = RENDERERS[agent]()

    assert "The instrument to analyze is `000660.KS`" in prompt
    assert "South Korea-listed equity" in prompt
