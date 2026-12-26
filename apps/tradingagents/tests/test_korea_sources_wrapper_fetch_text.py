from __future__ import annotations

from tradingagents.dataflows import korea_sources

from .http_test_support import build_response as _response


def test_fetch_text_wrapper_uses_monkeypatched_request_text(monkeypatch):
    seen: dict[str, object] = {}

    def fake_request_text(url: str, **kwargs):
        seen["url"] = url
        seen["kwargs"] = kwargs
        return _response(url, 200, "wrapper-ok")

    monkeypatch.setattr(korea_sources, "_request_text", fake_request_text)

    result = korea_sources._fetch_text("https://example.com/api", params={"page": 1})

    assert result == "wrapper-ok"
    assert seen["url"] == "https://example.com/api"
    assert seen["kwargs"] == {
        "method": "GET",
        "params": {"page": 1},
        "data": None,
        "headers": None,
        "verify": True,
    }
