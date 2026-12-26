from __future__ import annotations

from app_context_support import render_policy_feeds


def test_fetch_korean_policy_feeds_can_skip_motie(monkeypatch):
    rendered = render_policy_feeds(monkeypatch, include_ecos=False, include_motie=False)

    assert "## BOK" in rendered
    assert "## MOFE" in rendered
    assert "## MOTIE" not in rendered
    assert "## ECOS" not in rendered
