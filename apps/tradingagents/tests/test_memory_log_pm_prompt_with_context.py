"""Portfolio-manager prompt context-section inclusion regression tests."""

from tradingagents.agents.managers.portfolio_manager import create_portfolio_manager

from .memory_log_pm_llm_support import _structured_pm_llm
from .memory_log_pm_state_support import _make_pm_state


def test_pm_prompt_includes_past_context_section():
    captured = {}
    llm = _structured_pm_llm(captured)
    pm_node = create_portfolio_manager(llm)
    state = _make_pm_state(
        past_context="[2026-01-05 | NVDA | Buy | +5.0% | +2.0% | 5d]\nGreat call."
    )

    pm_node(state)

    assert "Lessons from prior decisions and outcomes" in captured["prompt"]
    assert "Great call." in captured["prompt"]
