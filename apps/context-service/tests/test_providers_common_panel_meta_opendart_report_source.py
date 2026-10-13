from __future__ import annotations

from common_panel_meta_report_source_test_support import (
    build_broker_reports_panel_with_opendart_snapshot,
)


def test_build_panel_meta_infers_report_entry_source_and_published_at_from_opendart_body_snapshot():
    panel = build_broker_reports_panel_with_opendart_snapshot()

    entry = panel["meta"]["report_entries"][0]
    assert entry["source"] == "OpenDART 본문"
    assert entry["published_at"] == "2026-05-15"
