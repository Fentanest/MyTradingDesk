"""P10: the Portfolio Manager must state a price target and a holding period.

``PortfolioDecision`` has ``price_target`` and ``time_horizon``, but the prompt's
list of required outputs stopped at item 5, so both stayed None and the exported
plan shipped ``"take_profit": null, "price_target": null, "time_horizon": null``
— an entry with no exit — even though the prose in the same run named a
2,400,000~2,600,000원 first target.
"""

from __future__ import annotations

import pytest

from tradingagents.agents.managers.portfolio_manager import create_portfolio_manager

from .execution_agents_prompt_audit_test_support import (
    make_portfolio_manager_state,
    portfolio_manager_llm,
)


def _prompt(**kwargs) -> str:
    captured = {}
    create_portfolio_manager(portfolio_manager_llm(captured))(
        make_portfolio_manager_state(**kwargs)
    )
    return captured["prompt"]


@pytest.mark.unit
def test_price_target_and_time_horizon_are_required_outputs():
    prompt = _prompt()

    assert "6. price target and time horizon" in prompt
    assert "`price_target`" in prompt
    assert "`time_horizon`" in prompt


@pytest.mark.unit
def test_the_prompt_says_why_an_empty_exit_field_is_not_acceptable():
    prompt = _prompt()

    assert "the only exit levels the downstream execution record can read" in prompt
    assert "leaving them empty ships an entry with no exit" in prompt
    assert "still name the level at which you would trim" in prompt


@pytest.mark.unit
def test_staged_stops_must_be_stated_stage_by_stage():
    prompt = _prompt()

    assert "invalidate / revisit conditions" in prompt
    assert "if you use a staged stop, give every stage with its own number" in prompt
