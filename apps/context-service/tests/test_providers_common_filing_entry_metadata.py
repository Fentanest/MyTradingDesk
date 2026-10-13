from __future__ import annotations

from common_filing_entries_test_support import extract_common_filing_entries


def test_extract_filing_entries_keeps_dart_link_and_receipt_metadata():
    entries = extract_common_filing_entries()

    assert entries[0]["link"] == "https://dart.fss.or.kr/dsaf001/main.do?rcpNo=20260515002842"
    assert entries[0]["receipt_no"] == "20260515002842"
    assert entries[0]["source"] == "OpenDART 공시"
