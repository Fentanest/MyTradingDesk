from __future__ import annotations

from fastapi.testclient import TestClient

from service.app import create_app


def fetch_health_sources_response() -> dict:
    client = TestClient(create_app())
    response = client.get("/health/sources")
    assert response.status_code == 200
    return response.json()
