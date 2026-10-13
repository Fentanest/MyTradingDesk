from __future__ import annotations

from common_panel_meta_report_entry_inference_test_support import (
    build_broker_reports_panel_with_dotted_date_summary,
)


def test_build_panel_meta_infers_report_dotted_date_from_summary():
    panel = build_broker_reports_panel_with_dotted_date_summary()

    entry = panel["meta"]["report_entries"][0]
    assert entry["published_at"] == "26.05.21"
