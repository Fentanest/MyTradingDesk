"""Fixtures for the prompt-audit regressions on the three execution agents.

Research Manager, Trader and Portfolio Manager are the seats whose text becomes
``structured_trade_plan.json`` / the ENTRY_SIGNAL variables, so their prompts
are asserted against real ``ResearchPlan`` / ``TraderProposal`` /
``PortfolioDecision`` round-trips rather than bare mocks.
"""

from __future__ import annotations

from unittest.mock import MagicMock

from tradingagents.agents.schemas import (
    PortfolioDecision,
    PortfolioRating,
    ResearchPlan,
    TraderAction,
    TraderProposal,
)

from .debate_prompt_audit_test_support import ANALYST_REPORTS

RESOLVED_CONTEXT = (
    "The instrument to analyze is `000660.KS`. Resolved identity: Company: SK hynix Inc.; "
    "Business classification: Technology / Semiconductors."
)


def _capture(captured: dict, value):
    structured = MagicMock()
    structured.invoke.side_effect = lambda prompt: (
        captured.__setitem__("prompt", prompt) or value
    )
    llm = MagicMock()
    llm.with_structured_output.return_value = structured
    return llm


def research_manager_llm(captured: dict):
    return _capture(
        captured,
        ResearchPlan(
            recommendation=PortfolioRating.HOLD,
            rationale="Balanced view across both sides.",
            strategic_actions="Hold current position; reassess after earnings.",
        ),
    )


def trader_llm(captured: dict):
    return _capture(
        captured,
        TraderProposal(action=TraderAction.BUY, reasoning="Strong setup."),
    )


def portfolio_manager_llm(captured: dict):
    return _capture(
        captured,
        PortfolioDecision(
            rating=PortfolioRating.HOLD,
            executive_summary="Hold the position; await catalyst.",
            investment_thesis="Balanced view; neither side carried the debate.",
        ),
    )


def make_research_manager_state(*, past_context: str = "", instrument_context: str | None = None):
    state = {
        "company_of_interest": "000660.KS",
        "asset_type": "stock",
        "market_profile": "kr",
        "past_context": past_context,
        **ANALYST_REPORTS,
        "investment_debate_state": {
            "history": "### Bull Round 1 Report\nPER is really 10.8배.\n\n### Bear Round 1 Report\n실제 PER은 30.8배.",
            "bull_history": "PER is really 10.8배.",
            "bear_history": "실제 PER은 30.8배.",
            "current_response": "",
            "judge_decision": "",
            "count": 2,
        },
    }
    if instrument_context is not None:
        state["instrument_context"] = instrument_context
    return state


def make_trader_state(*, instrument_context: str | None = None):
    state = {
        "company_of_interest": "000660.KS",
        "asset_type": "stock",
        "market_profile": "kr",
        **ANALYST_REPORTS,
        "investment_plan": "**Recommendation**: Overweight\n**Strategic Actions**: stage the entry.",
    }
    if instrument_context is not None:
        state["instrument_context"] = instrument_context
    return state


def make_portfolio_manager_state(
    *, past_context: str = "", instrument_context: str | None = None
):
    state = {
        "company_of_interest": "000660.KS",
        "asset_type": "stock",
        "market_profile": "kr",
        "past_context": past_context,
        **ANALYST_REPORTS,
        "investment_plan": "**Recommendation**: Overweight\n**Rationale**: multi-line\nplan body.",
        "trader_investment_plan": "**Action**: Buy\n**Entry Price**: 1816000\n**Stop Loss**: 1750000",
        "risk_debate_state": {
            "history": "### Aggressive Analyst — Round 1\nBody.",
            "aggressive_history": "",
            "conservative_history": "",
            "neutral_history": "",
            "judge_decision": "",
            "current_aggressive_response": "",
            "current_conservative_response": "",
            "current_neutral_response": "",
            "count": 3,
        },
    }
    if instrument_context is not None:
        state["instrument_context"] = instrument_context
    return state
