from __future__ import annotations

from tradingagents.agents.schemas import PortfolioRating, ResearchPlan

from .structured_llm_test_support import structured_llm


def structured_research_manager_llm(captured: dict, plan: ResearchPlan | None = None):
    if plan is None:
        plan = ResearchPlan(
            recommendation=PortfolioRating.HOLD,
            rationale="Balanced view across both sides.",
            strategic_actions="Hold current position; reassess after earnings.",
        )
    return structured_llm(captured, plan)
