from __future__ import annotations

from app_context_build_history_load_support import load_bundle_with_recent_build_history


def test_load_or_build_bundle_records_recent_build_metadata(monkeypatch):
    captured: list[dict] = []

    load_bundle_with_recent_build_history(monkeypatch, captured)

    assert len(captured) == 1
    assert captured[0]["recorded_at"].endswith("Z")
    assert captured[0]["build_kind"] == "force_refresh"
    assert captured[0]["ticker"] == "005930"
    assert captured[0]["warning_count"] == 1
