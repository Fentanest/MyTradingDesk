from __future__ import annotations

from kr_policy_skip_motie_test_support import render_policy_feeds_without_motie


def test_fetch_korean_policy_feeds_can_skip_motie(monkeypatch):
    rendered = render_policy_feeds_without_motie(monkeypatch)

    assert "## BOK" in rendered
    assert "## MOFE" in rendered
    assert "## MOTIE" not in rendered
    assert "## ECOS" not in rendered
