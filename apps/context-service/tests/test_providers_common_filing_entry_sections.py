from __future__ import annotations

from common_filing_entries_test_support import extract_common_filing_entries


def test_extract_filing_entries_skips_diagnostic_sections_and_keeps_analysis_sections():
    entries = extract_common_filing_entries()

    assert len(entries) == 1
    assert entries[0]["title"] == "OpenDART periodic-report body snapshot for 009150.KS"
    assert [section["title"] for section in entries[0]["analysis_sections"]] == [
        "본문 발췌",
        "주석 하이라이트",
    ]
