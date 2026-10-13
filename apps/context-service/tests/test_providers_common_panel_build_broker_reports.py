from __future__ import annotations

from common_panel_build_broker_reports_test_support import build_broker_reports_panel


def test_build_panel_extracts_structured_broker_report_entries():
    panel = build_broker_reports_panel()

    entry = panel["meta"]["report_entries"][0]
    assert entry["company"] == "삼성전자"
    assert entry["broker"] == "미래에셋증권"
    assert entry["published_at"] == "2026-05-23"
    assert entry["views"] == "180"
    assert entry["link"] == "https://example.com/report.pdf"
    assert "HBM 수요" in entry["excerpt"]
    assert entry["bullets"] == ["Target price raised to KRW 120,000."]
