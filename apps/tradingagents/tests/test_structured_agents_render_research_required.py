"""Tests for required ResearchPlan render fields."""

import pytest

from tradingagents.agents.schemas import PortfolioRating, ResearchPlan, render_research_plan


@pytest.mark.unit
class TestRenderResearchPlanRequired:
    def test_required_fields(self):
        plan = ResearchPlan(
            recommendation=PortfolioRating.OVERWEIGHT,
            rationale="Bull case carried; tailwinds intact.",
            strongest_bull_reason="AI demand stays strong.",
            strongest_bear_reason="Valuation is full.",
            decisive_factor="Demand durability beat valuation concerns.",
            adjacent_alternative="Hold",
            why_not_adjacent_alternative="Evidence was too one-sided for Hold.",
            strategic_actions="Build position over two weeks; cap at 5%.",
            invalidate_revisit_conditions="Revisit if demand guidance weakens.",
        )
        markdown = render_research_plan(plan)
        assert "**Recommendation**: Overweight" in markdown
        assert "**Rationale**: Bull case carried" in markdown
        assert "**Strongest Bull Reason**: AI demand stays strong." in markdown
        assert "**Why Not Adjacent Alternative**: Evidence was too one-sided for Hold." in markdown
        assert "**Strategic Actions**: Build position" in markdown
        assert "**Invalidate / Revisit Conditions**: Revisit if demand guidance weakens." in markdown
