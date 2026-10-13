from __future__ import annotations

from app_health_board_test_support import build_health_board_client


def fetch_health_board_payload(monkeypatch, recent_builds=None) -> dict:
    client = build_health_board_client(monkeypatch, recent_builds)
    response = client.get("/health/board")
    assert response.status_code == 200
    return response.json()
