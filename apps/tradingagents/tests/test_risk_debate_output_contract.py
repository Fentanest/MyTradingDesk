"""F10 / P16 / S4-10: the risk seats' output instructions must not contradict.

"End with a compact operating block that explicitly states: - Preferred sizing
..." sat next to "Output conversationally as if you are speaking without any
special formatting". The model resolved the conflict by ignoring the second
sentence and emitting hundreds of lines of markdown under a different heading
every round, so nothing downstream could lift the block, and the seats also
declared meeting-level verdicts that belong to the Portfolio Manager.
"""

from __future__ import annotations

import pytest

from tradingagents.agents.risk_mgmt.aggressive_debator import create_aggressive_debator
from tradingagents.agents.risk_mgmt.conservative_debator import create_conservative_debator
from tradingagents.agents.risk_mgmt.neutral_debator import create_neutral_debator

from .debate_prompt_audit_test_support import capturing_llm, make_risk_state

FACTORIES = [
    create_aggressive_debator,
    create_conservative_debator,
    create_neutral_debator,
]
IDS = ["aggressive", "conservative", "neutral"]


def _prompt_for(factory) -> str:
    captured = {}
    factory(capturing_llm(captured))(make_risk_state())
    return captured["prompt"]


@pytest.mark.unit
@pytest.mark.parametrize("factory", FACTORIES, ids=IDS)
def test_no_blanket_no_formatting_instruction_remains(factory):
    prompt = _prompt_for(factory)

    assert "without any special formatting" not in prompt


@pytest.mark.unit
@pytest.mark.parametrize("factory", FACTORIES, ids=IDS)
def test_operating_block_uses_fixed_machine_readable_labels(factory):
    prompt = _prompt_for(factory)

    for label in (
        "**Preferred Sizing**:",
        "**Invalidation Trigger**:",
        "**Monitoring Signal**:",
        "**Hedge Stance**:",
    ):
        assert label in prompt, f"missing stable operating-block label {label}"


@pytest.mark.unit
@pytest.mark.parametrize("factory", FACTORIES, ids=IDS)
def test_body_is_prose_and_the_seat_may_not_declare_the_verdict(factory):
    prompt = _prompt_for(factory)

    assert "no document headings (`#`, `##`, `###`)" in prompt
    assert "Do not declare a verdict for the meeting" in prompt
    assert "you are one voice in the debate, not its chair" in prompt
    assert "under roughly 800 words" in prompt
