from tradingagents.dataflows import korea_sources


HTML_PAYLOAD = """
<html>
  <body>
    <a href="https://tossinvest.com/stocks/A005930/community">community</a>
    <script type="application/ld+json">
      {
        "@type": "QAPage",
        "mainEntity": {
          "suggestedAnswer": [
            {
              "text": "삼성전자 좋아보임\\nHBM 기대감 유지",
              "author": {"name": "토스주주"},
              "dateCreated": "2026-05-22T10:15:00",
              "url": "https://www.tossinvest.com/community/posts/123",
              "upvoteCount": 7
            }
          ]
        }
      }
    </script>
  </body>
</html>
"""


def render_toss_stock_community_from_env(monkeypatch) -> str:
    monkeypatch.setenv("TOSSINVEST_COMMUNITY_HTML", HTML_PAYLOAD)
    monkeypatch.delenv("TOSSINVEST_COMMUNITY_EXPORT_PATH", raising=False)
    monkeypatch.delenv("TOSSINVEST_COMMUNITY_EXPORT_DIR", raising=False)

    def fake_get(*args, **kwargs):
        raise RuntimeError("offline")

    monkeypatch.setattr(korea_sources.requests, "get", fake_get)
    return korea_sources.fetch_toss_stock_community("005930.KS", limit=1)
