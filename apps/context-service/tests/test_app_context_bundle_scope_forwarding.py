from __future__ import annotations

from app_context_bundle_scope_alias_test_support import fetch_bundle_scope_alias_payload


def test_bundle_endpoint_normalizes_scope_for_provider_call(monkeypatch):
    _, calls = fetch_bundle_scope_alias_payload(monkeypatch)

    assert calls == [("kr", "005930", "2026-05-23", False, "company_overview")]
