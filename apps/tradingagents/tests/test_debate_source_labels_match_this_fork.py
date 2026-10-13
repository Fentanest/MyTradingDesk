"""P15: downstream seats must see this fork's real source labels.

Upstream's ``Social media sentiment report`` / ``Latest world affairs news``
labels survived the fork, but here ``sentiment_report`` merges OpenDART
disclosures, domestic media, broker notes and retail boards, and ``news_report``
is a ticker-first catalyst report. The stale labels taught five downstream
agents to discount the highest-reliability Korean primary sources as social
noise — in the audited run the bull/bear pair emitted ``(Sentiment)`` four times
against 67 ``(Market)`` citations, and attributed the broker target price to
``(News)`` instead.
"""

from __future__ import annotations

import pytest

from tradingagents.agents.managers.research_manager import create_research_manager
from tradingagents.agents.researchers.bear_researcher import create_bear_researcher
from tradingagents.agents.researchers.bull_researcher import create_bull_researcher
from tradingagents.agents.risk_mgmt.aggressive_debator import create_aggressive_debator
from tradingagents.agents.risk_mgmt.conservative_debator import create_conservative_debator
from tradingagents.agents.risk_mgmt.neutral_debator import create_neutral_debator
from tradingagents.agents.trader.trader import create_trader

from .debate_prompt_audit_test_support import (
    capturing_llm,
    make_researcher_state,
    make_risk_state,
)
from .execution_agents_prompt_audit_test_support import (
    make_research_manager_state,
    make_trader_state,
    research_manager_llm,
    trader_llm,
)

STALE_LABELS = (
    "Social media sentiment report",
    "Social Media Sentiment Report",
    "Latest world affairs news",
    "Latest World Affairs Report",
)


def _plain_prompt(factory, state) -> str:
    captured = {}
    factory(capturing_llm(captured))(state)
    return captured["prompt"]


def _prompts() -> dict[str, str]:
    rm_captured, trader_captured = {}, {}
    create_research_manager(research_manager_llm(rm_captured))(make_research_manager_state())
    create_trader(trader_llm(trader_captured))(make_trader_state())
    return {
        "bull": _plain_prompt(create_bull_researcher, make_researcher_state()),
        "bear": _plain_prompt(create_bear_researcher, make_researcher_state()),
        "aggressive": _plain_prompt(create_aggressive_debator, make_risk_state()),
        "conservative": _plain_prompt(create_conservative_debator, make_risk_state()),
        "neutral": _plain_prompt(create_neutral_debator, make_risk_state()),
        "research_manager": rm_captured["prompt"],
        "trader": "\n".join(m["content"] for m in trader_captured["prompt"]),
    }


@pytest.mark.unit
def test_no_agent_still_carries_an_upstream_label():
    for agent, prompt in _prompts().items():
        for stale in STALE_LABELS:
            assert stale not in prompt, f"{agent} still labels a report '{stale}'"


@pytest.mark.unit
def test_every_agent_describes_the_real_sentiment_and_news_sources():
    for agent, prompt in _prompts().items():
        lowered = prompt.lower()
        assert "multi-source sentiment report" in lowered, agent
        assert "official disclosures, domestic media, broker notes" in lowered, agent
        assert "news and catalyst report" in lowered, agent
        assert "ticker catalysts first, then sector, then macro" in lowered, agent
