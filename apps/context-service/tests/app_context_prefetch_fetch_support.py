from __future__ import annotations

from fastapi.testclient import TestClient

from service.app import create_app


def fetch_prefetch_response() -> dict:
    client = TestClient(create_app())
    response = client.post(
        "/api/context/kr/005930/prefetch",
        params={"analysis_date": "2026-05-23"},
        json={"scopes": ["financials", "reports", "official"], "force_refresh": False},
    )
    assert response.status_code == 200
    return response.json()
