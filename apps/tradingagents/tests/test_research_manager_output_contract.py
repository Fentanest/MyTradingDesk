"""S4-12 / A5-09: the Research Manager's output list must match ``ResearchPlan``.

Item 5 used to bundle action-now, sizing bias and the invalidate / revisit
conditions into one line even though ``strategic_actions`` and
``invalidate_revisit_conditions`` are separate schema fields, so the model wrote
both and duplicated the stop discussion. ``recommendation`` and ``rationale``
were never requested at all, which is why the free-text fallback had no reason
to emit a ``**Recommendation**:`` label — and without it
``structured_trade_plan.variables.entry.action`` goes empty.
"""

from __future__ import annotations

import pytest


from .execution_agents_prompt_audit_test_support import research_manager_prompt


@pytest.mark.unit
def test_recommendation_is_an_explicit_output_requirement():
    prompt = research_manager_prompt()

    assert "1. the recommendation itself, exactly one of Buy / Overweight / Hold / Underweight / Sell" in prompt


@pytest.mark.unit
def test_strategic_actions_and_invalidation_are_separate_items():
    prompt = research_manager_prompt()

    assert "6. strategic actions" in prompt
    assert "Keep the invalidate / revisit conditions OUT of this item" in prompt
    assert "7. invalidate / revisit conditions" in prompt
    assert "not repeated inside the strategic actions" in prompt


@pytest.mark.unit
def test_prior_outcomes_are_injected_with_a_usage_instruction():
    prompt = research_manager_prompt(past_context="[2026-06-18 | SPCX | Underweight | -4.0%]\nStop was too wide.")

    assert "**Prior decisions and outcomes for this desk:**" in prompt
    assert "Stop was too wide." in prompt
    assert "Name at least one lesson you are applying" in prompt


@pytest.mark.unit
def test_prior_outcomes_section_is_omitted_when_memory_is_empty():
    prompt = research_manager_prompt()

    assert "Prior decisions and outcomes" not in prompt
