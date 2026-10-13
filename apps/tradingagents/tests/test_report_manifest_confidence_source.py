"""``confidence`` must say whether it is a judgement or a restatement of the rating.

``_confidence_from_rating`` maps Overweight to "medium-high" deterministically.
Emitting that under a bare ``confidence`` key reads like a second, independent
signal, so a sizing rule computing rating x confidence double-counts the rating.
"""

from __future__ import annotations

from datetime import datetime

import pytest

from tradingagents.report_manifest import build_structured_report

from .report_manifest_real_report_test_support import (
    PORTFOLIO_DECISION_000660,
    RESEARCH_PLAN_000660,
    TRADER_PLAN_000660,
)


def _structured(portfolio_decision: str) -> dict:
    return build_structured_report(
        {
            "investment_plan": RESEARCH_PLAN_000660,
            "trader_investment_plan": TRADER_PLAN_000660,
            "final_trade_decision": portfolio_decision,
        },
        ticker="000660.KS",
        analysis_date="2026-07-27",
        generated_at=datetime(2026, 7, 27, 22, 56, 38),
        run_id="run-000660",
        market_profile="kr",
        signal="Overweight",
    )


@pytest.mark.unit
class TestConfidenceSource:
    def test_model_confidence_is_used_and_labelled(self):
        plan = _structured(PORTFOLIO_DECISION_000660)["trade_plan"]

        assert plan["confidence"] == "Medium"
        assert plan["confidence_source"] == "model"

    def test_rating_derived_confidence_is_labelled_as_derived(self):
        without_confidence = PORTFOLIO_DECISION_000660.replace(
            "**Confidence**: Medium\n\n", ""
        )

        plan = _structured(without_confidence)["trade_plan"]

        assert plan["confidence"] == "medium-high"
        assert plan["confidence_source"] == "derived_from_rating"
