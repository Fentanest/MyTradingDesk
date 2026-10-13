from __future__ import annotations

from common_panel_meta_broker_action_summary_test_support import (
    build_broker_reports_panel_with_broker_action_summary,
)


def test_build_panel_meta_infers_report_entry_fields_from_broker_action_summary():
    panel = build_broker_reports_panel_with_broker_action_summary()

    entry = panel["meta"]["report_entries"][0]
    assert entry["source"] == "브로커 코멘터리 다이제스트"
    assert entry["broker"] == "Tigress Financial"
    assert entry["action_entries"][0]["broker"] == "Tigress Financial"
    assert entry["action_entries"][0]["action"] == "main"
    assert entry["action_entries"][0]["from_grade"] == "Strong Buy"
    assert entry["action_entries"][0]["to_grade"] == "Strong Buy"
