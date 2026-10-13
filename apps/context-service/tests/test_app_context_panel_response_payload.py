from __future__ import annotations

from app_context_panel_fetch_test_support import fetch_panel_payload


def test_panel_endpoint_surfaces_payload_fields(monkeypatch):
    payload, _ = fetch_panel_payload(monkeypatch)

    assert payload["markdown"] == "official panel"
    assert payload["bundle_status"] == "ok"
    assert payload["scope"] == "official"
    assert payload["source_status"]["official"] == "ok"
    assert payload["source_timings_ms"]["official_filing_body"] == 42
    assert payload["stale_reason"] == "cached upstream timeout"
    assert payload["last_refresh_at"] == "2026-05-23T12:00:00Z"
    assert payload["cache_ttl_seconds"] == 900
    assert payload["sources"][0]["source"] == "SEC filing body"
    assert payload["sources"][0]["reliability_tier"] == "High"
