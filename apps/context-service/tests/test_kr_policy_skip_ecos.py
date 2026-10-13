from __future__ import annotations

from kr_policy_skip_ecos_test_support import render_policy_feeds_without_ecos


def test_fetch_korean_policy_feeds_can_skip_ecos(monkeypatch):
    rendered = render_policy_feeds_without_ecos(monkeypatch)

    assert "## BOK" in rendered
    assert "## MOFE" in rendered
    assert "## MOTIE" in rendered
    assert "## ECOS" not in rendered
