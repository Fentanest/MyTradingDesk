from __future__ import annotations

from common_panel_meta_filing_test_support import (
    build_official_filings_panel_with_basic_entry,
)


def test_build_panel_meta_extracts_filing_entries():
    panel = build_official_filings_panel_with_basic_entry()

    entries = panel["meta"]["filing_entries"]
    assert len(entries) == 1
    assert entries[0]["title"] == "주요 공시"
    assert entries[0]["link"] == "https://dart.example/filing"
    assert entries[0]["summary"] == "매출 성장률이 개선되었습니다."
    assert entries[0]["bullets"] == ["영업이익 개선"]
