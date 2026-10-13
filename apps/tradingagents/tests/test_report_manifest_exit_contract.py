"""The exit half of the rule-8 contract must actually carry exit levels.

``take_profit`` used to be an alias of the PM's valuation ``price_target``, so an
automated exit would have queued a limit order at a multi-month target. And when
no target was parsed the ``EXIT_SIGNAL`` variable degenerated to
``analysis_date;ticker;rating;signal`` — no level, no horizon.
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


def _structured(trader_plan: str = TRADER_PLAN_000660) -> dict:
    return build_structured_report(
        {
            "investment_plan": RESEARCH_PLAN_000660,
            "trader_investment_plan": trader_plan,
            "final_trade_decision": PORTFOLIO_DECISION_000660,
        },
        ticker="000660.KS",
        analysis_date="2026-07-27",
        generated_at=datetime(2026, 7, 27, 22, 56, 38),
        run_id="run-000660",
        market_profile="kr",
        signal="Overweight",
    )


@pytest.mark.unit
class TestExitContract:
    def test_trader_scale_out_level_beats_the_valuation_target(self):
        plan = _structured()["trade_plan"]

        assert plan["take_profit"] == 2400000.0
        assert plan["take_profit_source"] == "trade_plan"

    def test_price_target_is_the_documented_fallback(self):
        trader_without_take_profit = TRADER_PLAN_000660.replace(
            "**Take Profit**: 2400000.0\n\n", ""
        )

        plan = _structured(trader_without_take_profit)["trade_plan"]

        assert plan["take_profit"] == 2400000.0
        assert plan["take_profit_source"] == "price_target"

    def test_exit_variable_carries_a_level_and_a_horizon(self):
        exit_variable = _structured()["variables"]["exit"]

        assert exit_variable["fields"]["take_profit"] == 2400000.0
        assert exit_variable["fields"]["time_horizon"] == "3~6개월"
        assert "take_profit=2400000" in exit_variable["value"]
        assert "time_horizon=3~6개월" in exit_variable["value"]

    def test_thesis_top_reasons_are_populated(self):
        thesis = _structured()["thesis"]

        assert thesis["top_reasons"] == [
            "HBM 점유율",
            "PER 10.8배",
            "현금 36조 원",
        ]

    def test_invalidators_and_confirmations_are_not_headings(self):
        plan = _structured()["trade_plan"]

        assert plan["invalidators"]
        assert plan["required_confirmations"]
        assert not any(item.startswith("#") for item in plan["invalidators"])
        assert not any(item.startswith("#") for item in plan["required_confirmations"])
