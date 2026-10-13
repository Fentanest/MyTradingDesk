from __future__ import annotations

from fastapi.testclient import TestClient

from service.app import create_app


def fetch_financial_statement_response() -> dict:
    client = TestClient(create_app())
    response = client.get(
        "/api/context/kr/005930/financials",
        params={"analysis_date": "2026-05-23"},
    )
    assert response.status_code == 200
    return response.json()
