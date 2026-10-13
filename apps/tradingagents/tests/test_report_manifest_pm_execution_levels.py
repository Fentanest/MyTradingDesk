"""The Portfolio Manager's levels override the Trader's in the execution contract.

The PM is the last decision maker in the pipeline. When the risk debate makes it
re-state entry / stop, the structured plan must carry the PM's numbers — the
2026-07-27 ``000660.KS`` run shipped the trader's 1,514,000 stop (-16.6% from
entry) after the PM had mandated 1,750,000 (-3.6%).
"""

from __future__ import annotations

from datetime import datetime

import pytest

from tradingagents.report_manifest import build_report_manifest, build_structured_report

from .report_manifest_real_report_test_support import (
    PORTFOLIO_DECISION_000660,
    RESEARCH_PLAN_000660,
    TRADER_PLAN_000660,
)


def _final_state(portfolio_decision: str = PORTFOLIO_DECISION_000660) -> dict:
    return {
        "investment_plan": RESEARCH_PLAN_000660,
        "trader_investment_plan": TRADER_PLAN_000660,
        "final_trade_decision": portfolio_decision,
    }


def _structured(final_state: dict) -> dict:
    return build_structured_report(
        final_state,
        ticker="000660.KS",
        analysis_date="2026-07-27",
        generated_at=datetime(2026, 7, 27, 22, 56, 38),
        run_id="run-000660",
        market_profile="kr",
        signal="Overweight",
    )


@pytest.mark.unit
class TestPortfolioManagerExecutionLevels:
    def test_pm_levels_win_over_the_trader_proposal(self):
        plan = _structured(_final_state())["trade_plan"]

        assert plan["entry_price"] == 1816000.0
        assert plan["stop_loss"] == 1750000.0

    def test_max_loss_assumption_follows_the_pm_stop(self):
        payload = _structured(_final_state())

        assert payload["risk"]["max_loss_assumption"]["percent_from_entry"] == pytest.approx(
            3.6344, abs=1e-3
        )

    def test_trader_levels_are_kept_when_the_pm_restates_none(self):
        pm_without_levels = "\n\n".join(
            block
            for block in PORTFOLIO_DECISION_000660.split("\n\n")
            if not block.startswith(("**Entry Price**", "**Stop Loss**"))
        )

        plan = _structured(_final_state(pm_without_levels))["trade_plan"]

        assert plan["entry_price"] == 1816000.0
        assert plan["stop_loss"] == 1514000.0

    def test_manifest_uses_the_same_override(self):
        manifest = build_report_manifest(
            _final_state(),
            ticker="000660.KS",
            analysis_date="2026-07-27",
            generated_at=datetime(2026, 7, 27, 22, 56, 38),
            run_id="run-000660",
            market_profile="kr",
            signal="Overweight",
        )

        assert manifest["trade_plan"]["stop_loss"] == 1750000.0
        assert "stop_loss=1750000" in manifest["variables"]["entry"]["value"]
