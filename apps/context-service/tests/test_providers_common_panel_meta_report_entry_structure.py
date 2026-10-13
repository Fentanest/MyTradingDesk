from __future__ import annotations

from common_panel_meta_report_entry_test_support import (
    build_broker_reports_panel_with_structured_report_entries,
)


def test_build_panel_meta_extracts_report_entry_structure():
    panel = build_broker_reports_panel_with_structured_report_entries()

    entries = panel["meta"]["report_entries"]
    assert len(entries) == 2
    assert entries[0]["title"] == "리포트 A"
    assert entries[0]["summary"] == "목표주가 상향 조정"
    assert entries[0]["bullets"][:2] == ["핵심 포인트 1", "핵심 포인트 2"]
