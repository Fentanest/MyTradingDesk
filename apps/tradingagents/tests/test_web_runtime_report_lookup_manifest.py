from __future__ import annotations

from .runtime_report_lookup_build_support import build_report_lookup_results_fixture
from .runtime_report_lookup_run_fixture_support import build_report_lookup_runs


def test_build_report_lookup_results_projects_manifest_and_structured_payloads(
    tmp_path,
):
    lookup = build_report_lookup_results_fixture(*build_report_lookup_runs(tmp_path))

    item = lookup["items"][0]
    assert item["ticker"] == "NVDA"
    assert item["ticker_aliases"] == ["NVDA", "nvda"]
    assert item["analysis_date"] == "2026-05-26"
    assert item["signal"] == "BUY"
    assert item["market_profile"] == "us"
    assert item["research_plan"] == {"entry_price": "100"}
    assert item["trade_plan"] == {"stop_loss": "90"}
    assert item["thesis"] == {"summary": "bullish"}
    assert item["risk"] == {"summary": "watch volatility"}
    assert item["sources"] == {"context_bundle_id": "context-1"}
    assert item["structured_trade_plan"] == {"entry_price": "100"}
    assert item["variables"] == {"entry_price": "100"}
