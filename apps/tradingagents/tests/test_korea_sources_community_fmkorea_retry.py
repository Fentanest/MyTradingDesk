import requests

from tradingagents.dataflows import korea_sources
from .http_test_support import build_response as _response
from .korea_sources_community_fmkorea_test_support import SECURITY_HTML


def test_fetch_fmkorea_stock_board_retries_transient_network_errors(monkeypatch):
    attempts = {"count": 0}

    def fake_request_text(url: str, **kwargs):
        if url == korea_sources._FMKOREA_STOCK_BOARD_URL:
            attempts["count"] += 1
            if attempts["count"] < 3:
                raise requests.ConnectionError("temporary dns failure")
            return _response(
                url,
                430,
                SECURITY_HTML,
                headers={"Retry-After": "300"},
            )
        if url == korea_sources._DC_KRSTOCK_SEARCH_URL:
            return _response(url, 200, "<html></html>")
        raise AssertionError(f"unexpected URL requested: {url}")

    monkeypatch.setattr(korea_sources, "_request_text", fake_request_text)
    monkeypatch.setattr(korea_sources.time, "sleep", lambda *_args, **_kwargs: None)

    result = korea_sources.fetch_fmkorea_stock_board(["현대모비스", "012330", "012330.KS"], limit=2)

    assert attempts["count"] == 3
    assert "HTTP 430" in result
    assert "fallback unavailable" in result
