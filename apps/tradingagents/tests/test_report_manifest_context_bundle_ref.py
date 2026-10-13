from datetime import datetime

from tradingagents.report_manifest import build_structured_report


def test_build_structured_report_emits_stable_context_bundle_ref_without_bundle():
    payload = build_structured_report(
        {
            "investment_plan": (
                "**Recommendation**: HOLD\n"
                "**Strategic Actions**: Wait for confirmation"
            ),
            "trader_investment_plan": (
                "**Action**: HOLD\n"
                "**Position Sizing**: 0%"
            ),
            "final_trade_decision": (
                "**Rating**: HOLD\n"
                "**Action Now**: Stay patient\n"
                "**Time Horizon**: 1M"
            ),
        },
        ticker="NVDA",
        analysis_date="2026-05-30",
        generated_at=datetime(2026, 5, 30, 10, 0, 0),
        run_id="run-no-bundle",
        market_profile="us",
        signal="HOLD",
        report_file=None,
        report_docx_file=None,
        context_bundle=None,
    )

    context_ref = payload["sources"]["context_bundle"]
    assert context_ref["requested_ticker"] == "NVDA"
    assert context_ref["normalized_ticker"] == "NVDA"
    assert context_ref["analysis_date"] == "2026-05-30"
    assert context_ref["market_profile"] == "us"
    assert context_ref["bundle_status"] is None
    assert context_ref["source_count"] == 0
    assert payload["sources"]["context_bundle_id"].startswith("context-")
    assert payload["variables"]["entry"]["name"] == "ENTRY_SIGNAL_2026_05_30_NVDA"
    assert payload["variables"]["exit"]["name"] == "EXIT_SIGNAL_2026_05_30_NVDA"
    assert payload["variables"]["entry"]["fields"]["signal"] == "HOLD"
    assert payload["variables"]["exit"]["fields"]["signal"] == "HOLD"
