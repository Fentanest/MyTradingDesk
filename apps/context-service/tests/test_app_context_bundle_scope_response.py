from __future__ import annotations

from app_context_bundle_scope_alias_test_support import fetch_bundle_scope_alias_payload


def test_bundle_endpoint_returns_normalized_scope_alias(monkeypatch):
    payload, _ = fetch_bundle_scope_alias_payload(monkeypatch)

    assert payload["scope"] == "company_overview"
