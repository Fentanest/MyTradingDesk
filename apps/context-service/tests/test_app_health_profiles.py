from __future__ import annotations

from app_health_profiles_test_support import fetch_health_profiles_payload


def test_health_profiles_endpoint(monkeypatch):
    payload = fetch_health_profiles_payload(monkeypatch)

    assert payload["status"] == "ok"
    assert payload["service"] == "context-service"
    assert payload["profiles"]["us"]["panel"]["company_news_limit"] == 11
    assert payload["profiles"]["kr"]["bundle"]["policy_include_ecos"] is True
