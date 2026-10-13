from tradingagents.dataflows import korea_sources

from .korea_sources_naver_discussion_legacy_support import LEGACY_DETAIL_HTML, LEGACY_LIST_HTML
from .korea_sources_naver_discussion_response_support import build_response


def test_fetch_naver_stock_discussion_legacy_detail_parser(monkeypatch):
    def fake_request_text(url: str, **kwargs):
        if url == korea_sources._NAVER_BOARD_URL:
            return build_response(url, 200, LEGACY_LIST_HTML)
        if url == korea_sources._NAVER_BOARD_DETAIL_URL.format(code="005930", nid="420656648"):
            return build_response(url, 200, LEGACY_DETAIL_HTML)
        raise AssertionError(f"unexpected URL requested: {url}")

    monkeypatch.setattr(korea_sources, "_request_text", fake_request_text)

    result = korea_sources.fetch_naver_stock_discussion("005930.KS", limit=1)

    assert "와 이게 머선 일이고 왜 30만원을 뚫지못하는가?" in result
    assert "노맥" in result
    assert "삼전 30만원이 왜 이렇게 무겁냐" in result
