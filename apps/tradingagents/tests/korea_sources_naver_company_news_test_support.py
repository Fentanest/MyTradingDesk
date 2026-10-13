import requests

from tradingagents.dataflows import korea_sources


def _response(
    url: str,
    status_code: int,
    body: str,
    *,
    headers: dict[str, str] | None = None,
) -> requests.Response:
    response = requests.Response()
    response.status_code = status_code
    response.url = url
    response._content = body.encode("utf-8")
    response.encoding = "utf-8"
    response.headers.update(headers or {})
    return response


IFRAME_HTML = """
<html>
  <body>
    <td class="title">
      <a href="/item/news_read.naver?office_id=001&article_id=0012345678">삼성전자, HBM 공급 확대 기대</a>
    </td>
    <td class="info">연합뉴스</td>
    <td class="date">2026.05.22 08:15</td>
  </body>
</html>
"""

ARTICLE_HTML = """
<html>
  <body>
    <article id="dic_area">
      삼성전자가 차세대 HBM 공급 확대 기대감으로 강세를 보였다.
    </article>
  </body>
</html>
"""




def render_naver_finance_company_news(monkeypatch) -> str:
    def fake_request_text(url: str, **kwargs):
        if url == korea_sources._NAVER_FINANCE_NEWS_IFRAME_URL:
            return _response(url, 200, IFRAME_HTML)
        if url == korea_sources._NAVER_MOBILE_NEWS_URL.format(office_id="001", article_id="0012345678"):
            return _response(url, 200, ARTICLE_HTML)
        raise AssertionError(f"unexpected URL requested: {url}")

    monkeypatch.setattr(korea_sources, "_request_text", fake_request_text)
    return korea_sources.fetch_naver_finance_company_news("005930.KS", limit=1)
