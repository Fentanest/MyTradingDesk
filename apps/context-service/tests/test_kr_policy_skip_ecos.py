from __future__ import annotations

from app_context_support import render_policy_feeds


def test_fetch_korean_policy_feeds_can_skip_ecos(monkeypatch):
    rendered = render_policy_feeds(monkeypatch, include_ecos=False)

    assert "## BOK" in rendered
    assert "## MOFE" in rendered
    assert "## MOTIE" in rendered
    assert "## ECOS" not in rendered
