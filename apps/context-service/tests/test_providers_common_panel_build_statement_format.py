from __future__ import annotations

from common_panel_build_financials_test_support import build_financials_panel_from_csv_fallback


def test_build_panel_restores_statement_format_from_csv_fallback():
    panel = build_financials_panel_from_csv_fallback()

    assert panel["meta"]["statement_format"]["unit_label"] == "백만USD"
    assert panel["meta"]["statement_format"]["scale"] == "million"
    assert panel["meta"]["statement_format"]["current_period_label"] == "2026-03-31"
    assert panel["meta"]["statement_format"]["previous_period_label"] == "2025-12-31"
