from __future__ import annotations

from kr_toss_export_html_test_support import render_toss_community_from_export_html


def test_fetch_toss_stock_community_prefers_export_html(monkeypatch, tmp_path):
    rendered = render_toss_community_from_export_html(monkeypatch, tmp_path)

    assert "## Toss Securities community for 005930.KS" in rendered
    assert "- Author: 닉네임" in rendered
    assert "- Upvotes: 7" in rendered
    assert "- Content excerpt: 테스트 본문" in rendered
