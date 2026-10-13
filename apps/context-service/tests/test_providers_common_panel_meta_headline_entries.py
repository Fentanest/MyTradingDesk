from __future__ import annotations

from common_panel_meta_headline_entries_test_support import (
    build_headlines_panel_with_structured_entries,
)


def test_build_panel_meta_extracts_headline_entries():
    panel = build_headlines_panel_with_structured_entries()

    entries = panel["meta"]["headline_entries"]
    assert len(entries) == 2
    assert entries[0]["title"] == "첫 번째 기사"
    assert entries[0]["source"] == "한경비즈니스"
    assert entries[0]["published_at"] == "2026.05.23 09:04"
    assert entries[0]["link"] == "https://example.com/article-1"
    assert entries[0]["excerpt"] == "기사 요약 1"
    assert entries[0]["full_excerpt"] == "기사 요약 1"
    assert entries[0]["link_status"] == "available"
    assert entries[1]["title"] == "두 번째 기사"
    assert entries[1]["excerpt"] == "본문 문단 2"
    assert entries[1]["link_status"] == "missing"
