from __future__ import annotations

from kr_naver_discussion_test_support import render_naver_stock_discussion


def test_fetch_naver_stock_discussion_renders_api_posts(monkeypatch):
    rendered = render_naver_stock_discussion(monkeypatch)

    assert "## Naver stock discussion for 005930.KS" in rendered
    assert "### 테스트 글" in rendered
    assert "- Writer: 작성자" in rendered
    assert "- Content excerpt: 본문 요약" in rendered
