from __future__ import annotations

from kr_toss_defer_metadata_lookup_test_support import (
    render_toss_community_with_deferred_metadata_lookup,
)


def test_fetch_toss_stock_community_can_defer_metadata_lookup(monkeypatch):
    rendered = render_toss_community_with_deferred_metadata_lookup(monkeypatch)

    assert "## Toss Securities community for 005930.KS" in rendered
    assert "Source: deferred in full bundle" in rendered
    assert "Topic: 삼성전자" in rendered
    assert "Status: deferred in full bundle" in rendered
    assert "direct community panel fetches Toss metadata and the richer comment feed on demand" in rendered
