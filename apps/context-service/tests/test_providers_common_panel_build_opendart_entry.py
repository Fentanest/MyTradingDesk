from __future__ import annotations

from common_panel_build_official_filings_test_support import build_official_filings_panel


def test_build_panel_extracts_structured_opendart_filing_entry():
    panel = build_official_filings_panel()

    dart_entry = panel["meta"]["filing_entries"][1]
    assert dart_entry["receipt_date"] == "2026-05-21"
    assert dart_entry["receipt_no"] == "20260521000123"
    assert dart_entry["link"] == "https://dart.example.com/filing"
