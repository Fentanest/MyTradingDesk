from __future__ import annotations

from app_context_build_history_capture_support import (
    patch_bundle_build_history_capture,
)
from app_context_build_history_storage_support import (
    patch_bundle_build_history_storage,
)


def patch_bundle_build_history(monkeypatch, captured: list[dict]):
    patch_bundle_build_history_storage(monkeypatch)
    patch_bundle_build_history_capture(monkeypatch, captured)
