from __future__ import annotations

from common_panel_meta_report_entry_inference_test_support import (
    build_broker_reports_panel_with_iso_broker_summary,
)


def test_build_panel_meta_infers_broker_without_iso_prefix_pollution():
    panel = build_broker_reports_panel_with_iso_broker_summary()

    entry = panel["meta"]["report_entries"][0]
    assert entry["broker"] == "Tigress Financial"
    assert entry["published_at"] == "2026-05-14 21:39:01"
