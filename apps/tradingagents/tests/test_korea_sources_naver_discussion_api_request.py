import json

from tradingagents.dataflows import korea_sources

from .korea_sources_naver_discussion_api_support import build_naver_discussion_api_payload
from .korea_sources_naver_discussion_response_support import build_response


def test_fetch_naver_stock_discussion_api_request_contract(monkeypatch):
    api_requests: list[dict[str, object]] = []

    payload = build_naver_discussion_api_payload()

    def fake_request_text(url: str, **kwargs):
        if url == korea_sources._NAVER_DISCUSSION_API_URL:
            api_requests.append({"params": kwargs.get("params") or {}, "headers": kwargs.get("headers") or {}})
            return build_response(url, 200, json.dumps(payload, ensure_ascii=False))
        raise AssertionError(f"unexpected URL requested: {url}")

    monkeypatch.setattr(korea_sources, "_request_text", fake_request_text)

    result = korea_sources.fetch_naver_stock_discussion("005930.KS", limit=2)

    assert api_requests
    request = api_requests[0]
    params = request["params"]
    headers = request["headers"]

    assert params["itemCode"] == "005930"
    assert params["discussionType"] == "domesticStock"
    assert params["isHolderOnly"] == "false"
    assert params["excludesItemNews"] == "true"
    assert params["isItemNewsOnly"] == "false"
    assert headers["Accept"] == "application/json, text/plain, */*"
    assert headers["Referer"] == "https://stock.naver.com/domestic/stock/005930/discussion?chip=all"
