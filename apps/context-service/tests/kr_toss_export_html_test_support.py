from __future__ import annotations

from service.providers.adapters import kr_toss


def render_toss_community_from_export_html(monkeypatch, tmp_path) -> str:
    monkeypatch.setattr(
        kr_toss.requests,
        "get",
        lambda *args, **kwargs: (_ for _ in ()).throw(RuntimeError("offline")),
    )
    html_path = tmp_path / "A005930.html"
    html_path.write_text(
        """
        <a href="/stocks/A005930/community">community</a>
        <script type="application/ld+json">
        {
          "@type": "QAPage",
          "mainEntity": {
            "suggestedAnswer": [
              {
                "text": "테스트 본문",
                "author": {"name": "닉네임"},
                "dateCreated": "2026-05-23T10:20:30Z",
                "url": "https://www.tossinvest.com/community/posts/123",
                "upvoteCount": 7
              }
            ]
          }
        }
        </script>
        """,
        encoding="utf-8",
    )
    monkeypatch.setenv("TOSSINVEST_COMMUNITY_EXPORT_DIR", str(tmp_path))
    monkeypatch.delenv("TOSSINVEST_COMMUNITY_EXPORT_PATH", raising=False)
    monkeypatch.delenv("TOSSINVEST_COMMUNITY_HTML", raising=False)
    return kr_toss.fetch_toss_stock_community("005930.KS", "삼성전자", limit=1)
