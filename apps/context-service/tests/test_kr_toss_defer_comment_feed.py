from __future__ import annotations

from kr_toss_defer_comment_feed_test_support import (
    render_toss_community_with_deferred_comment_feed,
)


def test_fetch_toss_stock_community_can_defer_comment_feed(monkeypatch):
    rendered, requested_urls = render_toss_community_with_deferred_comment_feed(
        monkeypatch
    )

    assert requested_urls == ["https://wts-info-api.tossinvest.com/api/v2/stock-infos/A005930"]
    assert "Source: public TossInvest API metadata" in rendered
    assert "Status: deferred in full bundle" in rendered
    assert "Subject ID: subject-guid-123" in rendered
