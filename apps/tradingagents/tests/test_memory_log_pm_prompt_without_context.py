"""Portfolio-manager prompt empty-context omission regression tests."""

from tradingagents.agents.managers.portfolio_manager import create_portfolio_manager

from .memory_log_pm_llm_support import _structured_pm_llm
from .memory_log_pm_state_support import _make_pm_state


def test_pm_prompt_omits_lessons_section_when_past_context_empty():
    """PM prompt omits the lessons section entirely when past_context is empty."""
    captured = {}
    llm = _structured_pm_llm(captured)
    pm_node = create_portfolio_manager(llm)
    state = _make_pm_state(past_context="")

    pm_node(state)

    assert "Lessons from prior decisions" not in captured["prompt"]
