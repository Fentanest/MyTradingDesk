"""Tests for rating-enum rendering in ResearchPlan output."""

import pytest

from tradingagents.agents.schemas import PortfolioRating, ResearchPlan, render_research_plan


@pytest.mark.unit
class TestRenderResearchPlanRatings:
    def test_all_5_tier_ratings_render(self):
        for rating in PortfolioRating:
            plan = ResearchPlan(
                recommendation=rating,
                rationale="r",
                strategic_actions="s",
            )
            markdown = render_research_plan(plan)
            assert f"**Recommendation**: {rating.value}" in markdown
