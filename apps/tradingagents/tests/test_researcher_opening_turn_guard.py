"""A5-01: the debate opener must not be told to rebut an argument nobody made.

The Bull Researcher is the first node of the research debate, so round 1 runs
with ``history`` and ``current_response`` both "". The prompt still ordered it
to "refute the bear's concerns", and the model complied by inventing a bear
position — including declaring the exchange-reported PER a data error and
substituting its own — after which the invented frame drove the whole debate
and the fabricated figure became the plan's decisive factor.
"""

from __future__ import annotations

import pytest

from tradingagents.agents.researchers.bear_researcher import create_bear_researcher
from tradingagents.agents.researchers.bull_researcher import create_bull_researcher

from .debate_prompt_audit_test_support import capturing_llm, make_researcher_state


@pytest.mark.unit
def test_bull_opening_turn_forbids_inventing_a_bear_position():
    captured = {}
    create_bull_researcher(capturing_llm(captured))(make_researcher_state())
    prompt = captured["prompt"]

    assert "the bear has not spoken yet" in prompt
    assert "write no rebuttal section at all" in prompt
    assert "Last bear argument: (none — the bear has not spoken yet)" in prompt
    # The instruction that lost the fight must not be in the prompt at all.
    assert "refute the bear's concerns" not in prompt
    assert "Bear Counterpoints" not in prompt


@pytest.mark.unit
def test_bull_rebuts_only_once_the_bear_has_actually_spoken():
    captured = {}
    state = make_researcher_state(
        bear_history="### Bear Round 1 Report\nValuation is stretched.",
        current_response="Bear Analyst: Valuation is stretched.",
        count=1,
        bear_round_count=1,
    )
    create_bull_researcher(capturing_llm(captured))(state)
    prompt = captured["prompt"]

    assert "Bear Counterpoints" in prompt
    assert "Rebut only what the bear actually wrote" in prompt
    assert "never introduce a bear claim yourself" in prompt
    assert "Last bear argument: Bear Analyst: Valuation is stretched." in prompt


@pytest.mark.unit
def test_bear_opening_turn_forbids_inventing_a_bull_position():
    captured = {}
    create_bear_researcher(capturing_llm(captured))(make_researcher_state())
    prompt = captured["prompt"]

    assert "the bull has not spoken yet" in prompt
    assert "write no rebuttal section at all" in prompt
    assert "Last bull argument: (none — the bull has not spoken yet)" in prompt
    assert "refute the bull's claims" not in prompt
    assert "Bull Counterpoints" not in prompt


@pytest.mark.unit
def test_bear_rebuts_only_once_the_bull_has_actually_spoken():
    captured = {}
    state = make_researcher_state(
        bull_history="### Bull Round 1 Report\nGrowth is intact.",
        current_response="Bull Analyst: Growth is intact.",
        count=1,
        bull_round_count=1,
    )
    create_bear_researcher(capturing_llm(captured))(state)
    prompt = captured["prompt"]

    assert "Bull Counterpoints" in prompt
    assert "Rebut only what the bull actually wrote" in prompt
    assert "never introduce a bull claim yourself" in prompt


@pytest.mark.unit
@pytest.mark.parametrize(
    "factory",
    [create_bull_researcher, create_bear_researcher],
    ids=["bull", "bear"],
)
def test_researchers_may_not_swap_a_reported_figure_for_their_own(factory):
    captured = {}
    factory(capturing_llm(captured))(make_researcher_state())
    prompt = captured["prompt"]

    assert "Every figure you use must come from the reports above" in prompt
    assert "you may not declare it a data error" in prompt
    assert "label it explicitly as your own estimate" in prompt
