from __future__ import annotations

from fastapi.testclient import TestClient

from service.app import create_app


def fetch_source_alias_response() -> dict:
    client = TestClient(create_app())
    response = client.get(
        "/sources/kr/005930/headlines",
        params={"analysis_date": "2026-05-23"},
    )
    assert response.status_code == 200
    return response.json()
