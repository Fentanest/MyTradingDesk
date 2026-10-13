from __future__ import annotations

from service.providers.adapters import kr_naver


def render_naver_stock_discussion(monkeypatch) -> str:
    monkeypatch.setattr(
        kr_naver,
        "_fetch_naver_stock_discussion_api_posts",
        lambda stock_code, limit=0: [
            {
                "id": "101",
                "itemCode": stock_code,
                "title": "테스트 글",
                "writtenAt": "2026-05-23T01:02:03Z",
                "writer": {"nickname": "작성자"},
                "contentJsonSwReplaced": '[{"value":"본문 요약"}]',
            }
        ],
    )
    return kr_naver.fetch_naver_stock_discussion("005930.KS", limit=1)
