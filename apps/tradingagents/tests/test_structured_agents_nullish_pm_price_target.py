"""Tests for nullish-string coercion on the PortfolioDecision price target."""

import pytest

from tradingagents.agents.schemas import PortfolioDecision, PortfolioRating


@pytest.mark.unit
class TestPortfolioDecisionNullishFloatCoercion:
    def test_pm_nullish_price_target_coerces_to_none(self):
        decision = PortfolioDecision(
            rating=PortfolioRating.OVERWEIGHT,
            executive_summary="s",
            investment_thesis="t",
            price_target="N/A",
        )
        assert decision.price_target is None
