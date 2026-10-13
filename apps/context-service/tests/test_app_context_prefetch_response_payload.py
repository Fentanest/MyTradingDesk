from __future__ import annotations

from app_context_prefetch_test_support import fetch_prefetch_payload


def test_prefetch_endpoint_returns_requested_scope_payload(monkeypatch):
    payload, _ = fetch_prefetch_payload(monkeypatch)

    assert payload["status"] == "ok"
    assert payload["requested_scopes"] == ["financials", "reports", "official"]
    assert payload["warmed_scopes"] == ["financials", "reports", "official"]
    assert payload["failed_scopes"] == []
    assert set(payload["scope_status"]) == {"financials", "reports", "official"}
