from __future__ import annotations

from fastapi.testclient import TestClient

from app_health_board_env_support import install_health_board_profile_env
from service.app import create_app


def fetch_health_profiles_payload(monkeypatch) -> dict:
    install_health_board_profile_env(monkeypatch)
    client = TestClient(create_app())
    response = client.get("/health/profiles")
    assert response.status_code == 200
    return response.json()
