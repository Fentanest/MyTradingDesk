from __future__ import annotations

from app_context_build_history_append_support import patch_bundle_build_history_append
from app_context_build_history_bundle_build_support import (
    patch_bundle_build_history_build,
)


def patch_bundle_build_history_capture(monkeypatch, captured: list[dict]):
    patch_bundle_build_history_append(monkeypatch, captured)
    patch_bundle_build_history_build(monkeypatch)
