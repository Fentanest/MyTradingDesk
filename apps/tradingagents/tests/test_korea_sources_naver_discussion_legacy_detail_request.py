import json

from tradingagents.dataflows import korea_sources

from .korea_sources_naver_discussion_legacy_support import LEGACY_DETAIL_HTML, LEGACY_LIST_HTML
from .korea_sources_naver_discussion_api_support import build_empty_naver_discussion_api_payload
from .http_test_support import (
    build_response,
    make_recorded_fake_request_text,
)


def test_fetch_naver_stock_discussion_legacy_detail_request_contract(monkeypatch):
    api_payload = build_empty_naver_discussion_api_payload()
    request_records: list[dict[str, object]] = []

    detail_url = korea_sources._NAVER_BOARD_DETAIL_URL.format(
        code="005930", nid="420656648"
    )
    fake_request_text = make_recorded_fake_request_text(
        request_records,
        [
            (
                korea_sources._NAVER_DISCUSSION_API_URL,
                build_response(
                    korea_sources._NAVER_DISCUSSION_API_URL,
                    200,
                    json.dumps(api_payload, ensure_ascii=False),
                ),
            ),
            (
                korea_sources._NAVER_BOARD_URL,
                build_response(korea_sources._NAVER_BOARD_URL, 200, LEGACY_LIST_HTML),
            ),
            (detail_url, build_response(detail_url, 200, LEGACY_DETAIL_HTML)),
        ],
    )

    monkeypatch.setattr(korea_sources, "_request_text", fake_request_text)

    korea_sources.fetch_naver_stock_discussion("005930.KS", limit=1)

    assert len(request_records) == 3

    api_request = request_records[0]
    board_request = request_records[1]
    detail_request = request_records[2]

    assert api_request["url"] == korea_sources._NAVER_DISCUSSION_API_URL
    api_params = api_request["params"]
    api_headers = api_request["headers"]
    assert api_params["itemCode"] == "005930"
    assert api_params["discussionType"] == "domesticStock"
    assert api_params["isHolderOnly"] == "false"
    assert api_params["excludesItemNews"] == "true"
    assert api_params["isItemNewsOnly"] == "false"
    assert api_headers["Accept"] == "application/json, text/plain, */*"
    assert api_headers["Referer"] == "https://stock.naver.com/domestic/stock/005930/discussion?chip=all"

    assert board_request["url"] == korea_sources._NAVER_BOARD_URL
    board_params = board_request["params"]
    assert board_params == {"code": "005930", "page": 1}

    assert detail_request["url"] == korea_sources._NAVER_BOARD_DETAIL_URL.format(
        code="005930",
        nid="420656648",
    )
    assert detail_request["params"] == {}
