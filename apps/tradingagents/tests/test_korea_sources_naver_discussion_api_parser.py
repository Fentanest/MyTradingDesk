import json

from tradingagents.dataflows import korea_sources

from .korea_sources_naver_discussion_api_support import build_naver_discussion_api_payload
from .korea_sources_naver_discussion_response_support import build_response


def test_fetch_naver_stock_discussion_api_parser_filters_non_matching_items(monkeypatch):
    payload = build_naver_discussion_api_payload()

    def fake_request_text(url: str, **kwargs):
        if url == korea_sources._NAVER_DISCUSSION_API_URL:
            return build_response(url, 200, json.dumps(payload, ensure_ascii=False))
        raise AssertionError(f"unexpected URL requested: {url}")

    monkeypatch.setattr(korea_sources, "_request_text", fake_request_text)

    result = korea_sources.fetch_naver_stock_discussion("005930.KS", limit=2)

    assert "정용진 도라이 회장" in result
    assert "30만원 뚫자" in result
    assert "하이닉스 글" not in result
    assert "예전부터 연예인병 관종" in result
    assert "종가 30만원 가자" in result
