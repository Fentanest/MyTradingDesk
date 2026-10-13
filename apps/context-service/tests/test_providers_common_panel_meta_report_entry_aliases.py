from __future__ import annotations

from common_panel_meta_report_entry_test_support import (
    build_broker_reports_panel_with_report_entry_aliases,
)


def test_build_panel_meta_extracts_report_entry_aliases():
    panel = build_broker_reports_panel_with_report_entry_aliases()

    entry = panel["meta"]["report_entries"][0]
    assert entry["company"] == "삼성전자"
    assert entry["broker"] == "미래에셋증권"
    assert entry["published_at"] == "26.05.21"
    assert entry["views"] == "1,234"
    assert entry["link"] == "https://example.com/report/1"
