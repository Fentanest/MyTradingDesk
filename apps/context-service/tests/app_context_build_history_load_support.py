from __future__ import annotations

from service.app import _load_or_build_bundle

from app_context_build_history_test_support import patch_bundle_build_history


def load_bundle_with_recent_build_history(monkeypatch, captured: list[dict]):
    patch_bundle_build_history(monkeypatch, captured)
    _load_or_build_bundle("kr", "005930", "2026-05-23", force_refresh=True, scope="bundle")
