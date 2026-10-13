from __future__ import annotations

from .runtime_restore_reports_fixture_support import (
    build_completed_run_with_saved_report,
)
from .runtime_restore_reports_manager_support import (
    build_runtime_restore_report_manager,
)


def test_manifest_for_run_falls_back_to_runtime_state_when_saved_manifest_missing(tmp_path, monkeypatch):
    manager, results_root = build_runtime_restore_report_manager(tmp_path, monkeypatch)
    run = build_completed_run_with_saved_report(
        results_root,
        ticker="005930.KS",
        analysis_date="2026-05-26",
        market_profile="kr",
        signal="BUY",
        report_sections={
            "investment_plan": "entry_price=81500",
            "trader_investment_plan": "price_target=92000",
            "final_trade_decision": "BUY",
        },
    )

    manifest = manager._manifest_for_run(run)

    assert manifest["ticker"] == "005930.KS"
    assert manifest["signal"] == "BUY"
    assert manifest["artifacts"]["markdown_report"].endswith("_complete_report.md")
    assert run.report_file and run.report_file.endswith("_complete_report.md")
