from __future__ import annotations

from common_panel_meta_meaningful_summary_test_support import (
    build_broker_reports_panel_with_meaningful_summary,
)


def test_build_panel_meta_prefers_meaningful_summary_over_headings_and_numbers():
    panel = build_broker_reports_panel_with_meaningful_summary()

    assert panel["meta"]["summary"] == "Market context: 코스피 / 전기전자"
    assert panel["meta"]["highlights"][0] == "Market context: 코스피 / 전기전자"
