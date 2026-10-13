from __future__ import annotations

from fastapi.testclient import TestClient

from service.app import create_app


def fetch_health_status_payload() -> dict:
    client = TestClient(create_app())
    response = client.get("/health")
    assert response.status_code == 200
    return response.json()
