"""A5-04 / F2: the Research Manager must judge the debate against the source reports.

Its prompt used to carry only ``instrument_context`` + the rating scale + the
debate history, while the three risk debaters received all four analyst
reports. With no way to check a quoted figure, the seat that writes the plan
the trader executes adopted whichever number was argued most confidently: a
bull-derived annualised PER became ``decisive_factor`` even though the market
report states the exchange PER and the bear had challenged the derivation, and
two distinct support levels were merged into a single hard stop that shipped as
``structured_trade_plan.stop_loss``.
"""

from __future__ import annotations

import pytest

from tradingagents.agents.managers.research_manager import create_research_manager

from .debate_prompt_audit_test_support import (
    FUNDAMENTALS_REPORT,
    MARKET_REPORT,
    NEWS_REPORT,
    SENTIMENT_REPORT,
)
from .execution_agents_prompt_audit_test_support import (
    make_research_manager_state,
    research_manager_llm,
)


def _prompt(**kwargs) -> str:
    captured = {}
    create_research_manager(research_manager_llm(captured))(
        make_research_manager_state(**kwargs)
    )
    return captured["prompt"]


@pytest.mark.unit
def test_all_four_analyst_reports_reach_the_prompt():
    prompt = _prompt()

    for body in (MARKET_REPORT, SENTIMENT_REPORT, NEWS_REPORT, FUNDAMENTALS_REPORT):
        assert body in prompt


@pytest.mark.unit
def test_reports_are_framed_as_the_source_of_record():
    prompt = _prompt()

    assert "**Analyst Reports — the source of record:**" in prompt
    assert "a number you cannot find here is a debater's own derivation" in prompt


@pytest.mark.unit
def test_contested_figures_must_be_adjudicated_before_the_decision():
    prompt = _prompt()

    assert "adjudicate every quantity the two sides quoted differently" in prompt
    assert "may not become your decisive factor until you have ruled on that challenge" in prompt
    assert "8. your ruling on each contested figure" in prompt


@pytest.mark.unit
def test_distinct_price_levels_may_not_be_merged_into_one():
    prompt = _prompt()

    assert "Take every price level you put in the plan from the market research report" in prompt
    assert "are separate levels even when they sit close together" in prompt


@pytest.mark.unit
def test_prompt_still_works_when_the_state_carries_no_reports():
    """Bare programmatic states (and older fixtures) must not raise."""
    captured = {}
    state = make_research_manager_state()
    for key in ("market_report", "sentiment_report", "news_report", "fundamentals_report"):
        state.pop(key)

    create_research_manager(research_manager_llm(captured))(state)

    assert "**Analyst Reports — the source of record:**" in captured["prompt"]
