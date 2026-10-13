from __future__ import annotations

from service import storage

from storage_test_support import patch_storage_settings


def test_bundle_build_history_roundtrip(tmp_path, monkeypatch):
    patch_storage_settings(tmp_path, monkeypatch)

    storage.append_bundle_build_history(
        {
            "recorded_at": "2026-05-24T10:00:00Z",
            "market": "kr",
            "ticker": "005930",
            "scope": "bundle",
            "status": "ok",
            "build_kind": "fresh_build",
        }
    )
    storage.append_bundle_build_history(
        {
            "recorded_at": "2026-05-24T10:01:00Z",
            "market": "us",
            "ticker": "NVDA",
            "scope": "reports",
            "status": "partial",
            "build_kind": "force_refresh",
        }
    )

    recent = storage.load_recent_bundle_build_history(limit=2)

    assert [entry["ticker"] for entry in recent] == ["NVDA", "005930"]
    assert recent[0]["build_kind"] == "force_refresh"
