from __future__ import annotations

import pytest

from .structured_agents_research_manager_test_support import (
    make_research_manager_state,
    structured_research_manager_llm,
)
from tradingagents.agents.managers.research_manager import create_research_manager
from tradingagents.agents.schemas import PortfolioRating, ResearchPlan


@pytest.mark.unit
class TestResearchManagerStructuredMarkdown:
    def test_structured_path_produces_rendered_markdown(self):
        captured = {}
        plan = ResearchPlan(
            recommendation=PortfolioRating.OVERWEIGHT,
            rationale="Bull case is stronger; AI tailwind intact.",
            strategic_actions="Build position gradually over two weeks.",
            decisive_factor="Demand beat skepticism.",
        )
        llm = structured_research_manager_llm(captured, plan)
        manager = create_research_manager(llm)
        result = manager(make_research_manager_state())
        investment_plan = result["investment_plan"]
        assert "**Recommendation**: Overweight" in investment_plan
        assert "**Rationale**: Bull case" in investment_plan
        assert "**Strategic Actions**: Build position" in investment_plan
