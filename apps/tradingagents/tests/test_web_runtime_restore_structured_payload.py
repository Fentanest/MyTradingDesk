from __future__ import annotations

from .runtime_restore_reports_fixture_support import (
    build_completed_run_with_saved_report,
)
from .runtime_restore_reports_manager_support import (
    build_runtime_restore_report_manager,
)


def test_structured_report_for_run_falls_back_to_runtime_state_when_saved_payload_missing(tmp_path, monkeypatch):
    manager, results_root = build_runtime_restore_report_manager(tmp_path, monkeypatch)
    run = build_completed_run_with_saved_report(
        results_root,
        ticker="NVDA",
        analysis_date="2026-05-26",
        market_profile="us",
        signal="HOLD",
        report_sections={
            "investment_plan": "entry_price=120.5",
            "trader_investment_plan": "stop_loss=110.0",
            "final_trade_decision": "HOLD",
        },
    )

    payload = manager._structured_report_for_run(run)

    assert payload is not None
    assert payload["ticker"] == "NVDA"
    assert payload["signal"] == "HOLD"
    assert payload["artifacts"]["markdown_report"].endswith("_complete_report.md")
    assert run.report_file and run.report_file.endswith("_complete_report.md")
