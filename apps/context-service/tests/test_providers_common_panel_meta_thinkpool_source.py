from __future__ import annotations

from common_panel_meta_report_source_test_support import (
    build_broker_reports_panel_with_thinkpool_summary,
)


def test_build_panel_meta_infers_report_entry_fields_from_thinkpool_style_summary():
    panel = build_broker_reports_panel_with_thinkpool_summary()

    entry = panel["meta"]["report_entries"][0]
    assert entry["source"] == "ThinkPool 구조화 시그널"
    assert entry["company"] == "삼성전자"
    assert entry["broker"] == "NH투자증권"
    assert entry["published_at"] == "05/22"
