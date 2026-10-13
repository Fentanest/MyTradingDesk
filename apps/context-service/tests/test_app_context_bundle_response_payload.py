from __future__ import annotations

from app_context_bundle_fetch_test_support import fetch_bundle_payload


def test_bundle_endpoint_surfaces_payload_fields(monkeypatch):
    payload, _ = fetch_bundle_payload(monkeypatch)

    assert payload["ticker"] == "005930"
    assert payload["panels"]["financials"]["markdown"] == "financials"
    assert payload["market_summary_cards"][0]["id"] == "official_snapshot"
