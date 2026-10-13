from __future__ import annotations

from app_context_prefetch_test_support import fetch_prefetch_payload


def test_prefetch_endpoint_warms_requested_scopes(monkeypatch):
    _, captured = fetch_prefetch_payload(monkeypatch)

    assert captured == [
        ("kr", "005930", "2026-05-23", False, "financials"),
        ("kr", "005930", "2026-05-23", False, "reports"),
        ("kr", "005930", "2026-05-23", False, "official"),
    ]
