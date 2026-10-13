from __future__ import annotations

from app_context_source_alias_fetch_test_support import fetch_source_alias_payload


def test_source_alias_endpoint_surfaces_payload_fields(monkeypatch):
    payload, _ = fetch_source_alias_payload(monkeypatch)

    assert payload["markdown"] == "headline panel"
    assert payload["scope"] == "headlines"
    assert payload["source_status"]["news"] == "ok"
    assert payload["last_refresh_at"] == "2026-05-23T12:00:00Z"
