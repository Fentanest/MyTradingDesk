from __future__ import annotations

from typing import Any

from tradingagents.context_service import fetch_context_bundle


class FakeResponse:
    def raise_for_status(self) -> None:
        return None

    def json(self) -> dict[str, Any]:
        return {"status": "ok"}


def test_fetch_context_bundle_forces_fresh_tradingagents_request(monkeypatch):
    captured: dict[str, Any] = {}

    def fake_get(url: str, *, params: dict[str, Any], timeout: int):
        captured["url"] = url
        captured["params"] = params
        captured["timeout"] = timeout
        return FakeResponse()

    monkeypatch.setattr("tradingagents.context_service.requests.get", fake_get)

    assert fetch_context_bundle("005930", "kr", "2026-06-15") == {"status": "ok"}
    assert captured["params"]["force_refresh"] == "true"
    assert captured["params"]["consumer"] == "tradingagents"
    assert captured["params"]["scope"] == "bundle"
