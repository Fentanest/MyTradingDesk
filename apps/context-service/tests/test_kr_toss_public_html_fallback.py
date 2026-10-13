from __future__ import annotations

from kr_toss_public_html_fallback_test_support import (
    render_toss_community_from_public_html_fallback,
)


def test_fetch_toss_stock_community_uses_single_public_html_fallback(monkeypatch):
    rendered, requested_urls = render_toss_community_from_public_html_fallback(
        monkeypatch
    )

    assert requested_urls == ["https://tossinvest.com/stocks/A005930/community"]
    assert "fallback-user" in rendered
    assert "HTML fallback 본문" in rendered
