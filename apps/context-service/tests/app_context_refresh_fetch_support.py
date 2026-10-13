from __future__ import annotations

from fastapi.testclient import TestClient

from service.app import create_app


def post_refresh_response() -> None:
    client = TestClient(create_app())
    response = client.post(
        "/api/context/kr/005930/refresh",
        params={"analysis_date": "2026-05-23"},
    )
    assert response.status_code == 200
