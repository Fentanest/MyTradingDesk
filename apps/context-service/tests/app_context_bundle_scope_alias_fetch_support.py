from __future__ import annotations

from fastapi.testclient import TestClient

from service.app import create_app


def fetch_bundle_scope_alias_response() -> dict:
    client = TestClient(create_app())
    response = client.get(
        "/api/context/kr/005930/bundle",
        params={"analysis_date": "2026-05-23", "scope": "company-overview"},
    )
    assert response.status_code == 200
    return response.json()
