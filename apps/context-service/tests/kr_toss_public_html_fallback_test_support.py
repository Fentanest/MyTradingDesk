from __future__ import annotations

from service.providers.adapters import kr_toss


def render_toss_community_from_public_html_fallback(
    monkeypatch,
) -> tuple[str, list[str]]:
    requested_urls: list[str] = []

    def fake_get(*args, **kwargs):
        raise RuntimeError("public api unavailable")

    def fake_fetch_text(url: str, timeout: float):
        requested_urls.append(url)
        return """
        <a href="/community/posts/999">community</a>
        <script type="application/ld+json">
        {
          "@type": "QAPage",
          "mainEntity": {
            "suggestedAnswer": [
              {
                "text": "HTML fallback 본문",
                "author": {"name": "fallback-user"},
                "dateCreated": "2026-05-23T10:20:30Z",
                "url": "https://www.tossinvest.com/community/posts/999",
                "upvoteCount": 3
              }
            ]
          }
        }
        </script>
        """

    monkeypatch.setattr(kr_toss.requests, "get", fake_get)
    monkeypatch.setattr(kr_toss, "fetch_text", fake_fetch_text)
    monkeypatch.delenv("TOSSINVEST_COMMUNITY_EXPORT_DIR", raising=False)
    monkeypatch.delenv("TOSSINVEST_COMMUNITY_EXPORT_PATH", raising=False)
    monkeypatch.delenv("TOSSINVEST_COMMUNITY_HTML", raising=False)

    rendered = kr_toss.fetch_toss_stock_community("005930.KS", "삼성전자", limit=1)
    return rendered, requested_urls
