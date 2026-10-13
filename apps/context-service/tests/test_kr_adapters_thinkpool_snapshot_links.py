from __future__ import annotations

from kr_thinkpool_snapshot_render_support import render_thinkpool_snapshot


def test_fetch_thinkpool_snapshot_renders_canonical_and_module_links(monkeypatch):
    rendered = render_thinkpool_snapshot(
        monkeypatch,
        headline_date="05/23",
        headline_sn=12345,
        modules_fetch=lambda stock_code: [
            {
                "module_name": "수급 분석",
                "module_title": "모듈 제목",
                "module_date": "05/23 18:45",
                "module_summary": "모듈 요약",
                "module_cnts": "상세",
                "module_url": "https://www.thinkpool.com/item/005930/trend",
            }
        ],
    )

    assert "- Link: https://www.thinkpool.com/item/005930" in rendered
    assert "### Recent ThinkPool headlines" in rendered
    assert "### 모듈 제목" in rendered
    assert "- Link: https://www.thinkpool.com/item/005930/trend" in rendered
