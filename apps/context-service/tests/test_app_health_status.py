from __future__ import annotations

from app_health_status_fetch_support import fetch_health_status_payload


def test_health_endpoint():
    payload = fetch_health_status_payload()

    assert payload["status"] == "ok"
    assert payload["service"] == "context-service"


def test_standard_live_and_ready_health_endpoints():
    from service.app import create_app
    from fastapi.testclient import TestClient

    client = TestClient(create_app())
    assert client.get("/health/live").json()["status"] == "live"
    assert client.get("/health/ready").json()["status"] == "ready"
