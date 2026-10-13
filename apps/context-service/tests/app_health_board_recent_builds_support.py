from __future__ import annotations

from service import app as service_app

from app_health_board_recent_builds_payload_support import (
    build_health_board_recent_builds_payload,
)


def install_health_board_recent_builds(monkeypatch, recent_builds=None) -> None:
    monkeypatch.setattr(
        service_app,
        "load_recent_bundle_build_history",
        lambda limit=12: recent_builds or build_health_board_recent_builds_payload(),
    )
