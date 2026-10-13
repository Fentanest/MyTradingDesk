from __future__ import annotations

from tradingagents.web.runtime_execution import build_final_state_summary_payload


def test_execution_helper_builds_final_summary_payload_from_inputs():
    payload = build_final_state_summary_payload(
        {
            "company_of_interest": "NVDA",
            "final_trade_decision": "BUY",
        },
        asset_type="stock",
        market_profile="us",
        analysis_date="2026-05-26",
        signal="BUY",
        report_manifest_file="/tmp/manifest.json",
        report_manifest={"ticker": "NVDA"},
        structured_report_file="/tmp/structured.json",
        canonical_structured_report_file="/tmp/canonical.json",
        structured_report={"ticker": "NVDA", "signal": "BUY"},
        individual_report_sections={"portfolio_manager": "BUY"},
        investment_debate_history="debate history",
        risk_debate_history="risk history",
    )

    assert payload["company_of_interest"] == "NVDA"
    assert payload["trade_date"] == "2026-05-26"
    assert payload["signal"] == "BUY"
    assert payload["individual_report_sections"]["portfolio_manager"] == "BUY"
    assert payload["report_manifest_file"] == "/tmp/manifest.json"
    assert payload["canonical_structured_report_file"] == "/tmp/canonical.json"
