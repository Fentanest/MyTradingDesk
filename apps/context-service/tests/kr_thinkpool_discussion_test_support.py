from __future__ import annotations

from service.providers.adapters import kr_thinkpool


def render_thinkpool_stock_discussion(monkeypatch) -> str:
    monkeypatch.setattr(
        kr_thinkpool,
        "_parse_thinkpool_discussion_list",
        lambda html: [
            {
                "code": "005930",
                "sn": "55",
                "title": "씽크풀 글",
                "writer": "분석가",
                "date": "2026-05-23 10:00",
                "views": "100",
                "recommends": "9",
                "opposes": "1",
                "comments": "3",
            }
        ],
    )
    monkeypatch.setattr(kr_thinkpool, "fetch_text", lambda *args, **kwargs: "<html/>")
    monkeypatch.setattr(
        kr_thinkpool,
        "_fetch_thinkpool_discussion_detail",
        lambda *args, **kwargs: {"content": "상세 본문", "regdate": "2026-05-23 10:01"},
    )
    return kr_thinkpool.fetch_thinkpool_stock_discussion("005930.KS", limit=1)
