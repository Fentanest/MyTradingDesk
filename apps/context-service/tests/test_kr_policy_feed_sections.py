from __future__ import annotations

from kr_policy_feed_sections_test_support import render_policy_feed_sections


def test_fetch_korean_policy_feeds_aggregates_sections(monkeypatch):
    rendered = render_policy_feed_sections(monkeypatch)

    assert "## BOK" in rendered
    assert "## ECOS" in rendered
    assert "## MOFE" in rendered
    assert "## MOTIE" in rendered
