"""Fixtures for the debate-prompt audit regressions (researchers + risk analysts).

Bodies are deliberately distinct strings so a test can assert *which* report a
prompt carried, and long enough (>= 80 chars) that ``render_context_sections``
treats them as dedupe candidates rather than short placeholders.
"""

from __future__ import annotations

from unittest.mock import MagicMock

MARKET_REPORT = (
    "MARKET-REPORT-BODY: reference close 1,816,000원. Bollinger lower band 1,514,207원 and "
    "SMA120 1,534,450원 are two separate levels; long invalidation sits at 1,750,000원. PER 30.8배."
)
SENTIMENT_REPORT = (
    "SENTIMENT-REPORT-BODY: OpenDART disclosures (reliability High), domestic media digest and a "
    "broker note carrying a 3,100,000원 target, plus retail-board tone."
)
NEWS_REPORT = (
    "NEWS-REPORT-BODY: ticker catalysts first (capex filing 7/22), then the semiconductor sector, "
    "then the macro block with UST 10Y at 4.69% and VIX at 18.58."
)
FUNDAMENTALS_REPORT = (
    "FUNDAMENTALS-REPORT-BODY: trailing revenue and margin history, with a forward PER estimated at "
    "roughly 12~15배 on the analyst's own normalisation."
)

ANALYST_REPORTS = {
    "market_report": MARKET_REPORT,
    "sentiment_report": SENTIMENT_REPORT,
    "news_report": NEWS_REPORT,
    "fundamentals_report": FUNDAMENTALS_REPORT,
}


def capturing_llm(captured: dict, content: str = "debate body"):
    """A plain (non-structured) LLM double that records the prompt it received."""

    def _invoke(prompt):
        captured["prompt"] = prompt
        return MagicMock(content=content)

    llm = MagicMock()
    llm.invoke.side_effect = _invoke
    return llm


def make_investment_debate_state(**overrides):
    state = {
        "bull_history": "",
        "bear_history": "",
        "history": "",
        "current_response": "",
        "judge_decision": "",
        "bull_round_count": 0,
        "bear_round_count": 0,
        "count": 0,
    }
    state.update(overrides)
    return state


def make_researcher_state(**debate_overrides):
    return {
        "company_of_interest": "000660.KS",
        "asset_type": "stock",
        "market_profile": "kr",
        **ANALYST_REPORTS,
        "investment_debate_state": make_investment_debate_state(**debate_overrides),
    }


def make_risk_debate_state(**overrides):
    state = {
        "aggressive_history": "",
        "conservative_history": "",
        "neutral_history": "",
        "history": "",
        "latest_speaker": "",
        "current_aggressive_response": "",
        "current_conservative_response": "",
        "current_neutral_response": "",
        "judge_decision": "",
        "count": 0,
    }
    state.update(overrides)
    return state


def make_risk_state(**debate_overrides):
    return {
        "company_of_interest": "000660.KS",
        "asset_type": "stock",
        "market_profile": "kr",
        **ANALYST_REPORTS,
        "trader_investment_plan": "**Action**: Buy\n**Entry Price**: 1816000\n**Stop Loss**: 1514000",
        "risk_debate_state": make_risk_debate_state(**debate_overrides),
    }
