from __future__ import annotations

from fastapi.testclient import TestClient

from service.app import create_app


def fetch_typed_content_response(path: str) -> dict:
    client = TestClient(create_app())
    response = client.get(path, params={"analysis_date": "2026-05-23"})
    assert response.status_code == 200
    return response.json()
