from __future__ import annotations

from app_health_board_fetch_support import fetch_health_board_payload


def test_health_board_recent_builds_payload(monkeypatch):
    payload = fetch_health_board_payload(monkeypatch)
    assert payload["recent_builds"][0]["ticker"] == "005930"
