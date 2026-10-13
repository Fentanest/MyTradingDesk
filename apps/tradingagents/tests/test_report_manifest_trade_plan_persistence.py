from tradingagents.report_manifest import (
    canonical_structured_report_path,
    load_structured_report,
    write_canonical_structured_report,
    write_structured_report,
)

from .report_manifest_trade_plan_test_support import build_trade_plan_payload


def test_build_structured_report_persists_trade_plan_payload(tmp_path):
    payload = build_trade_plan_payload()

    report_dir = tmp_path / "report"
    report_dir.mkdir()
    structured_file = write_structured_report(report_dir, payload)
    assert structured_file.exists()
    assert load_structured_report(report_dir) == payload

    canonical_file = write_canonical_structured_report(tmp_path, payload)
    assert canonical_file == canonical_structured_report_path(
        tmp_path,
        market_profile="kr",
        ticker="005930.KS",
        analysis_date="2026-05-24",
    )
    assert canonical_file.exists()
