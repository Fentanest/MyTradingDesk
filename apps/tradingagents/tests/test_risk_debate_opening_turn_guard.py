"""A5-02: the risk debate's opener must not attribute positions to silent seats.

``Trader -> Aggressive Analyst`` makes the aggressive seat the first risk node,
with every ``current_*_response`` still "". The old prompt ordered it to
"respond directly to each point made by the conservative and neutral analysts"
and buried the empty-opponent escape clause at the end of a wall of text; the
strong instruction won, and the positions it invented for the other two became
the agenda they then actually argued.
"""

from __future__ import annotations

import pytest

from tradingagents.agents.risk_mgmt.aggressive_debator import create_aggressive_debator
from tradingagents.agents.risk_mgmt.conservative_debator import create_conservative_debator
from tradingagents.agents.risk_mgmt.neutral_debator import create_neutral_debator

from .debate_prompt_audit_test_support import capturing_llm, make_risk_state

FACTORIES = {
    "aggressive": (create_aggressive_debator, ("conservative", "neutral")),
    "conservative": (create_conservative_debator, ("aggressive", "neutral")),
    "neutral": (create_neutral_debator, ("aggressive", "conservative")),
}


@pytest.mark.unit
@pytest.mark.parametrize("seat", sorted(FACTORIES))
def test_opening_turn_bans_attributing_positions_to_silent_analysts(seat):
    factory, (first, second) = FACTORIES[seat]
    captured = {}
    factory(capturing_llm(captured))(make_risk_state())
    prompt = captured["prompt"]

    assert "you are opening this debate" in prompt
    assert f'do not write a single sentence of the form "the {first} analyst says ..."' in prompt
    assert f'or "the {second} analyst says ..."' in prompt
    assert "Attributing a position to an analyst who has not spoken yet is a hard error" in prompt
    # The instruction that used to override the guard must be gone entirely.
    assert "respond directly to each point made by" not in prompt
    assert "Respond directly to their points" not in prompt


@pytest.mark.unit
@pytest.mark.parametrize("seat", sorted(FACTORIES))
def test_opening_turn_redirects_the_seat_onto_the_traders_actual_numbers(seat):
    factory, _labels = FACTORIES[seat]
    captured = {}
    factory(capturing_llm(captured))(make_risk_state())

    assert "check the trader's actual numbers" in captured["prompt"]


@pytest.mark.unit
@pytest.mark.parametrize("seat", sorted(FACTORIES))
def test_rebuttal_rule_switches_on_once_a_colleague_has_spoken(seat):
    factory, (first, second) = FACTORIES[seat]
    captured = {}
    state = make_risk_state(
        history="### Aggressive Analyst — Round 1\nBuy aggressively.",
        current_aggressive_response="Aggressive Analyst (Round 1): Buy aggressively.",
        current_conservative_response="Conservative Analyst (Round 1): Wait.",
        current_neutral_response="Neutral Analyst (Round 1): Stage it.",
        count=3,
    )
    factory(capturing_llm(captured))(state)
    prompt = captured["prompt"]

    assert "address only positions that appear verbatim in the blocks above" in prompt
    assert f"never invent a position for the {first} or {second} analyst" in prompt
    assert "you are opening this debate" not in prompt
