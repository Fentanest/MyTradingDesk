from __future__ import annotations

from app_context_bundle_cache_alias_load_support import (
    load_bundle_with_requested_alias_capture,
)


def test_load_or_build_bundle_preserves_requested_alias(monkeypatch):
    captured: dict[str, object] = {}

    bundle = load_bundle_with_requested_alias_capture(monkeypatch, captured)

    assert bundle["ticker"] == "A005930"
    assert bundle["requested_ticker"] == "A005930"
    assert bundle["overview"]["requested_ticker"] == "A005930"
    assert captured["stored_ticker"] == "005930"
    assert captured["stored_requested_ticker"] == "005930"
    assert captured["stored_overview_requested_ticker"] == "005930"
