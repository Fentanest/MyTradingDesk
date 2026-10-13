from __future__ import annotations

from datetime import datetime

from tradingagents.report_manifest import build_report_manifest


def build_sample_manifest() -> dict:
    return build_report_manifest(
        {
            "investment_plan": (
                "**Recommendation**: BUY\n"
                "**Strongest Bull Reason**: AI memory cycle remains strong\n"
                "**Strongest Bear Reason**: Valuation remains elevated\n"
                "**Decisive Factor**: Demand durability outpaces margin fears\n"
                "**Adjacent Alternative**: HOLD\n"
                "**Why Not Adjacent Alternative**: Evidence is too constructive for neutral sizing\n"
                "**Strategic Actions**: Build position on pullbacks"
                "\n**Invalidate / Revisit Conditions**: Revisit if demand guidance rolls over"
            ),
            "trader_investment_plan": (
                "**Action**: SCALE_IN\n"
                "**Entry Price**: 81,500\n"
                "**Stop Loss**: 77,000\n"
                "**Position Sizing**: 25%"
            ),
            "final_trade_decision": (
                "**Rating**: ACCUMULATE\n"
                "**Action Now**: Add on orderly pullbacks\n"
                "**Size Bias**: Medium starter\n"
                "**Price Target**: 92,000\n"
                "**Time Horizon**: 3M\n"
                "**Executive Summary**: Earnings momentum remains solid."
                "\n**Top 3 Reasons**: 1) Demand 2) Margin 3) Capex"
                "\n**Invalidate / Revisit Conditions**: Revisit if capex guidance softens"
            ),
        },
        ticker="005930.KS",
        analysis_date="2026-05-21",
        generated_at=datetime(2026, 5, 21, 9, 30, 0),
        run_id="run-1234",
        market_profile="kr",
        signal="BUY",
        report_file="/tmp/report.md",
        report_docx_file="/tmp/report.docx",
    )
