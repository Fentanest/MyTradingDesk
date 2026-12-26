from __future__ import annotations

import json

from tradingagents.dataflows import korea_sources

from .http_test_support import build_response as _response


def test_fetch_json_wrapper_uses_monkeypatched_request_text(monkeypatch):
    seen: dict[str, object] = {}

    def fake_request_text(url: str, **kwargs):
        seen["url"] = url
        seen["kwargs"] = kwargs
        return _response(url, 200, json.dumps({"ok": True, "items": [1, 2, 3]}))

    monkeypatch.setattr(korea_sources, "_request_text", fake_request_text)

    result = korea_sources._fetch_json("https://example.com/api", params={"page": 1}, headers={"x-header": "1"})

    assert result == {"ok": True, "items": [1, 2, 3]}
    assert seen["url"] == "https://example.com/api"
    assert seen["kwargs"] == {
        "params": {"page": 1},
        "headers": {"x-header": "1"},
        "verify": True,
    }
