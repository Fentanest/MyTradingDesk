from __future__ import annotations

from app_context_refresh_test_support import fetch_refresh_calls


def test_refresh_endpoint_forces_rebuild(monkeypatch):
    calls = fetch_refresh_calls(monkeypatch)

    assert calls == [("kr", "005930", "2026-05-23", True, "bundle")]
