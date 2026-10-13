from __future__ import annotations

from common_panel_meta_headline_digest_test_support import (
    build_headlines_panel_with_linkless_digest_entry,
)


def test_build_panel_meta_marks_linkless_headline_as_digest():
    long_excerpt = " ".join(["요약"] * 120)
    panel = build_headlines_panel_with_linkless_digest_entry()

    entry = panel["meta"]["headline_entries"][0]
    assert entry["title"] == "링크 없는 기사"
    assert entry["link"] == ""
    assert entry["link_status"] == "unavailable from upstream feed"
    assert entry["full_excerpt"] == long_excerpt
    assert entry["excerpt"].endswith("...")
