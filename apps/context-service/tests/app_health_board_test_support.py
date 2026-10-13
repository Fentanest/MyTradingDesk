from __future__ import annotations

from fastapi.testclient import TestClient

from app_health_board_env_support import install_health_board_profile_env
from app_health_board_recent_builds_support import install_health_board_recent_builds
from service.app import create_app


def build_health_board_client(monkeypatch, recent_builds=None) -> TestClient:
    install_health_board_profile_env(monkeypatch)
    install_health_board_recent_builds(monkeypatch, recent_builds)
    return TestClient(create_app())
