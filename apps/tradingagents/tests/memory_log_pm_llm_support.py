"""Structured-LLM fixture support for TradingMemoryLog PM regressions."""

from __future__ import annotations

from tradingagents.agents.schemas import PortfolioDecision, PortfolioRating

from .structured_llm_test_support import structured_llm


def _structured_pm_llm(captured: dict, decision: PortfolioDecision | None = None):
    """Build a MagicMock LLM whose with_structured_output binding captures the
    prompt and returns a real PortfolioDecision (so render_pm_decision works).
    """
    if decision is None:
        decision = PortfolioDecision(
            rating=PortfolioRating.HOLD,
            executive_summary="Hold the position; await catalyst.",
            investment_thesis="Balanced view; neither side carried the debate.",
        )
    return structured_llm(captured, decision)
