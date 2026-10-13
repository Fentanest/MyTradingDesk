from __future__ import annotations

from common_panel_build_official_filings_test_support import build_official_filings_panel


def test_build_panel_extracts_structured_sec_filing_entry():
    panel = build_official_filings_panel()

    sec_entry = panel["meta"]["filing_entries"][0]
    assert sec_entry["form"] == "10-Q"
    assert sec_entry["filed_at"] == "2026-05-22"
    assert sec_entry["accession_no"] == "000000-26-000001"
    assert sec_entry["source"] == "https://sec.example.com/filing"
