from __future__ import annotations

from kr_thinkpool_discussion_test_support import render_thinkpool_stock_discussion


def test_fetch_thinkpool_stock_discussion_renders_entries(monkeypatch):
    rendered = render_thinkpool_stock_discussion(monkeypatch)

    assert "## ThinkPool stock discussion for 005930.KS" in rendered
    assert "### 씽크풀 글" in rendered
    assert "- Writer: 분석가" in rendered
    assert "- Content excerpt: 상세 본문" in rendered
