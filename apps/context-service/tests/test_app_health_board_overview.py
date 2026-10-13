from __future__ import annotations

from app_health_board_fetch_support import fetch_health_board_payload


def test_health_board_overview_payload(monkeypatch):
    payload = fetch_health_board_payload(monkeypatch)
    assert payload["status"] == "ok"
    assert payload["service"] == "context-service"
    assert payload["bundle_ttl_seconds"] == payload["cache_ttl_seconds"]
    assert "kr" in payload["markets"]
    assert "us" in payload["markets"]
    assert payload["profiles"]["us"]["panel"]["company_news_limit"] == 11
    assert payload["profiles"]["kr"]["bundle"]["policy_include_ecos"] is True
    assert "bundle" in payload["bundle_scopes"]
