from __future__ import annotations

from common_panel_meta_filing_test_support import (
    build_official_filings_panel_with_opendart_snapshot,
)


def test_build_panel_meta_infers_official_filing_fields_from_snapshot_title_and_receipt():
    panel = build_official_filings_panel_with_opendart_snapshot()

    entry = panel["meta"]["filing_entries"][0]
    assert entry["source"] == "OpenDART 본문"
    assert entry["form"] == "분기보고서 (2026.03)"
    assert entry["filed_at"] == "2026-05-15"
    assert entry["accession_no"] == "20260515002181"
