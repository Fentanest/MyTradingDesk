from __future__ import annotations

from app_context_build_history_cache_read_support import (
    patch_bundle_build_history_cache_read,
)
from app_context_build_history_cache_write_support import (
    patch_bundle_build_history_cache_write,
)


def patch_bundle_build_history_storage(monkeypatch):
    patch_bundle_build_history_cache_read(monkeypatch)
    patch_bundle_build_history_cache_write(monkeypatch)
