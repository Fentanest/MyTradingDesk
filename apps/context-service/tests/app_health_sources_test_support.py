from __future__ import annotations

from app_health_sources_fetch_support import fetch_health_sources_response


def fetch_health_sources_payload():
    payload = fetch_health_sources_response()
    assert payload["status"] == "ok"
    assert "kr" in payload["markets"]
    assert "us" in payload["markets"]
    assert "bundle" in payload["bundle_scopes"]
    return payload
