from __future__ import annotations

from common_panel_meta_report_source_test_support import (
    build_broker_reports_panel_with_management_commentary_title,
)


def test_build_panel_meta_infers_report_entry_source_from_management_commentary_title():
    panel = build_broker_reports_panel_with_management_commentary_title()

    entry = panel["meta"]["report_entries"][0]
    assert entry["source"] == "실적발표/공시 내러티브"
