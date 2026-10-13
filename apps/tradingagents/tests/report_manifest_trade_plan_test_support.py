from datetime import datetime

from tradingagents.report_manifest import build_structured_report


def build_trade_plan_payload():
    return build_structured_report(
        {
            "investment_plan": (
                "**Recommendation**: BUY\n"
                "**Strongest Bull Reason**: Memory pricing is stabilizing\n"
                "**Strongest Bear Reason**: Valuation is rich\n"
                "**Decisive Factor**: AI server demand remains stronger than expected\n"
                "**Strategic Actions**: Wait for orderly pullback; confirm volume support"
                "\n**Invalidate / Revisit Conditions**: Revisit if demand guidance slips"
            ),
            "trader_investment_plan": (
                "**Action**: BUY\n"
                "**Entry Price**: 81500\n"
                "**Stop Loss**: 77000\n"
                "**Position Sizing**: 25%"
            ),
            "final_trade_decision": (
                "**Rating**: OVERWEIGHT\n"
                "**Action Now**: Scale in on weakness\n"
                "**Size Bias**: Medium starter\n"
                "**Price Target**: 92000\n"
                "**Time Horizon**: 3M\n"
                "**Executive Summary**: Earnings and AI demand remain supportive."
                "\n**Top 3 Reasons**: 1) Demand 2) Margin resilience 3) Mix improvement"
                "\n**Invalidate / Revisit Conditions**: Revisit if AI capex cadence weakens"
            ),
        },
        ticker="005930.KS",
        analysis_date="2026-05-24",
        generated_at=datetime(2026, 5, 24, 9, 0, 0),
        run_id="run-structured",
        market_profile="kr",
        signal="BUY",
        report_file="/tmp/report.md",
        report_docx_file="/tmp/report.docx",
        context_bundle={
            "status": "ok",
            "overview": {
                "requested_ticker": "005930",
                "normalized_ticker": "005930.KS",
                "analysis_date": "2026-05-24",
                "market_profile": "kr",
            },
            "source_timings_ms": {"market_snapshot": 120, "reports": 450},
        },
    )
