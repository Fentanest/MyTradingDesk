from __future__ import annotations

from common_panel_meta_recommendation_rows_test_support import (
    build_broker_reports_panel_with_recommendation_row,
)


def test_build_panel_meta_infers_report_entry_fields_from_recommendation_row_summary():
    panel = build_broker_reports_panel_with_recommendation_row()

    entry = panel["meta"]["report_entries"][0]
    assert entry["source"] == "브로커 코멘터리 다이제스트"
    assert entry["broker"] == "Tigress Financial"
    assert entry["published_at"] == "2026-05-20 00:00:00"
    assert entry["action_entries"][0]["action"] == "up"
    assert entry["action_entries"][0]["from_grade"] == "Hold"
    assert entry["action_entries"][0]["to_grade"] == "Buy"
