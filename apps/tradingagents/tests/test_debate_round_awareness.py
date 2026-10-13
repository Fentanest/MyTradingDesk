"""A5-05: every debate turn must know which round it is speaking in.

``bull_round_count`` / ``bear_round_count`` used to be computed *after* the LLM
call and only ever reached a markdown heading, and the risk debate had no round
counter at all. With no round awareness every turn re-argued the whole case
from scratch, so the Research Manager and Portfolio Manager read the same
argument three times and weighted it as three independent reasons.
"""

from __future__ import annotations

import pytest

from tradingagents.agents.researchers.bear_researcher import create_bear_researcher
from tradingagents.agents.researchers.bull_researcher import create_bull_researcher
from tradingagents.agents.risk_mgmt.aggressive_debator import create_aggressive_debator
from tradingagents.agents.risk_mgmt.conservative_debator import create_conservative_debator
from tradingagents.agents.risk_mgmt.debate_turns import risk_round_number
from tradingagents.agents.risk_mgmt.neutral_debator import create_neutral_debator

from .debate_prompt_audit_test_support import (
    capturing_llm,
    make_researcher_state,
    make_risk_state,
)


@pytest.mark.unit
def test_bull_first_turn_announces_round_one():
    captured = {}
    create_bull_researcher(capturing_llm(captured))(make_researcher_state())

    assert "Debate round: this is your round 1, the opening case." in captured["prompt"]


@pytest.mark.unit
def test_bull_later_turn_announces_its_round_and_bans_repetition():
    captured = {}
    state = make_researcher_state(
        bull_round_count=2,
        bear_round_count=2,
        bear_history="### Bear Round 2 Rebuttal\nStill stretched.",
        current_response="Bear Analyst: Still stretched.",
        count=4,
    )
    create_bull_researcher(capturing_llm(captured))(state)
    prompt = captured["prompt"]

    assert "Debate round: this is your round 3." in prompt
    assert "Do not restate a catalyst, statistic, or argument" in prompt


@pytest.mark.unit
def test_bear_later_turn_announces_its_round_and_bans_repetition():
    captured = {}
    state = make_researcher_state(
        bull_round_count=2,
        bear_round_count=1,
        bull_history="### Bull Round 2 Rebuttal\nStill cheap.",
        current_response="Bull Analyst: Still cheap.",
        count=3,
    )
    create_bear_researcher(capturing_llm(captured))(state)
    prompt = captured["prompt"]

    assert "Debate round: this is your round 2." in prompt
    assert "Do not restate a risk, statistic, or argument" in prompt


@pytest.mark.unit
@pytest.mark.parametrize(
    ("count", "expected"),
    [(0, 1), (1, 1), (2, 1), (3, 2), (5, 2), (6, 3), (8, 3)],
)
def test_risk_round_number_tracks_the_three_seat_rotation(count, expected):
    assert risk_round_number({"count": count}) == expected


@pytest.mark.unit
@pytest.mark.parametrize(
    "factory",
    [create_aggressive_debator, create_conservative_debator, create_neutral_debator],
    ids=["aggressive", "conservative", "neutral"],
)
def test_risk_seats_are_told_their_round_and_not_to_re_run_it(factory):
    captured = {}
    state = make_risk_state(
        count=3,
        history="### Aggressive Analyst — Round 1\nBody.",
        current_aggressive_response="Aggressive Analyst (Round 1): Body.",
        current_conservative_response="Conservative Analyst (Round 1): Body.",
        current_neutral_response="Neutral Analyst (Round 1): Body.",
    )
    factory(capturing_llm(captured))(state)
    prompt = captured["prompt"]

    assert "Debate round: this is round 2." in prompt
    assert "Do not re-run an argument or an operating block you have already delivered" in prompt
