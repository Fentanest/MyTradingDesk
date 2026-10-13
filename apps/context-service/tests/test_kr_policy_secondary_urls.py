from __future__ import annotations

from kr_policy_secondary_urls_test_support import (
    render_policy_feeds_without_secondary_urls,
)


def test_fetch_korean_policy_feeds_can_disable_secondary_urls(monkeypatch):
    rendered, captured = render_policy_feeds_without_secondary_urls(monkeypatch)

    assert "## BOK" in rendered
    assert "## MOFE" in rendered
    assert "## MOTIE" in rendered
    assert captured["mofe"] == [False]
    assert captured["motie"] == [False]
