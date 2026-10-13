"""A5-06: the risk transcript must carry turn boundaries and round labels.

The research debate already appends ``### Bull Round 2 Rebuttal`` style blocks;
the risk debate concatenated ``history + "\\n" + argument``, which glued the
speaker label onto the model's own first line and left the Portfolio Manager
unable to tell which round a number came from. In the audited run the PM quoted
the neutral analyst's round-3 sizing while round 2 said something else, with no
way to know which was current.
"""

from __future__ import annotations

import pytest

from tradingagents.agents.risk_mgmt.aggressive_debator import create_aggressive_debator
from tradingagents.agents.risk_mgmt.conservative_debator import create_conservative_debator
from tradingagents.agents.risk_mgmt.neutral_debator import create_neutral_debator

from .debate_prompt_audit_test_support import capturing_llm, make_risk_state

SEATS = [
    ("Aggressive", create_aggressive_debator, "aggressive_history"),
    ("Conservative", create_conservative_debator, "conservative_history"),
    ("Neutral", create_neutral_debator, "neutral_history"),
]


@pytest.mark.unit
@pytest.mark.parametrize(("speaker", "factory", "own_history"), SEATS, ids=[s[0] for s in SEATS])
def test_turn_is_appended_under_a_round_labelled_heading(speaker, factory, own_history):
    node = factory(capturing_llm({}, content="# My own H1 title\nbody text"))
    result = node(make_risk_state())["risk_debate_state"]

    heading = f"### {speaker} Analyst — Round 1"
    assert result["history"].startswith(heading)
    assert result[own_history].startswith(heading)
    # the model's own first line must land on its own line, not glued to a label
    assert f"{heading}\n# My own H1 title" in result["history"]


@pytest.mark.unit
@pytest.mark.parametrize(("speaker", "factory", "own_history"), SEATS, ids=[s[0] for s in SEATS])
def test_second_turn_is_separated_from_the_first_and_labelled_round_two(
    speaker, factory, own_history
):
    previous = f"### {speaker} Analyst — Round 1\nfirst turn body"
    node = factory(capturing_llm({}, content="second turn body"))
    state = make_risk_state(
        count=3,
        history=previous,
        **{own_history: previous},
    )
    result = node(state)["risk_debate_state"]

    assert f"### {speaker} Analyst — Round 2" in result["history"]
    assert "first turn body\n\n### " in result["history"]
    assert result[own_history].count("### ") == 2


@pytest.mark.unit
@pytest.mark.parametrize(("speaker", "factory", "own_history"), SEATS, ids=[s[0] for s in SEATS])
def test_latest_speaker_routing_key_is_unchanged(speaker, factory, own_history):
    """The router matches on ``latest_speaker``; round labels must not touch it."""
    node = factory(capturing_llm({}, content="body"))
    result = node(make_risk_state())["risk_debate_state"]

    assert result["latest_speaker"] == speaker
    assert result["count"] == 1
