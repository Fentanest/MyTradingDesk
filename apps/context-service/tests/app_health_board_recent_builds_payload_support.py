from __future__ import annotations


def build_health_board_recent_builds_payload() -> list[dict]:
    return [
        {
            "recorded_at": "2026-05-24T10:00:00Z",
            "market": "kr",
            "ticker": "005930",
            "scope": "bundle",
            "status": "ok",
            "build_kind": "fresh_build",
        }
    ]
