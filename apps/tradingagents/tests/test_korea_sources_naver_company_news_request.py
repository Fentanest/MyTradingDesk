from tradingagents.dataflows import korea_sources

from .http_test_support import build_response as _response
from .korea_sources_naver_company_news_test_support import (
    ARTICLE_HTML,
    IFRAME_HTML,
)


def test_fetch_naver_finance_company_news_request_contract(monkeypatch):
    api_calls: list[dict[str, object]] = []

    def fake_request_text(url: str, **kwargs):
        api_calls.append({"url": url, "params": kwargs.get("params") or {}, "headers": kwargs.get("headers") or {}})
        if url == korea_sources._NAVER_FINANCE_NEWS_IFRAME_URL:
            return _response(url, 200, IFRAME_HTML)
        if url == korea_sources._NAVER_MOBILE_NEWS_URL.format(office_id="001", article_id="0012345678"):
            return _response(url, 200, ARTICLE_HTML)
        raise AssertionError(f"unexpected URL requested: {url}")

    monkeypatch.setattr(korea_sources, "_request_text", fake_request_text)

    korea_sources.fetch_naver_finance_company_news("005930.KS", limit=1)

    assert len(api_calls) == 2

    assert api_calls[0]["url"] == korea_sources._NAVER_FINANCE_NEWS_IFRAME_URL
    assert api_calls[0]["params"] == {"code": "005930", "page": "", "clusterId": ""}
    assert api_calls[0]["headers"] == {"Referer": "https://finance.naver.com/item/news.naver?code=005930"}

    assert api_calls[1]["url"] == korea_sources._NAVER_MOBILE_NEWS_URL.format(
        office_id="001",
        article_id="0012345678",
    )
    assert api_calls[1]["params"] == {}
