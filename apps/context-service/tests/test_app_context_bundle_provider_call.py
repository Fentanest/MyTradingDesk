from __future__ import annotations

from app_context_bundle_fetch_test_support import fetch_bundle_payload


def test_bundle_endpoint_uses_provider(monkeypatch):
    _, captured = fetch_bundle_payload(monkeypatch)

    assert captured == [("kr", "005930", "2026-05-23", False, "bundle")]
