from __future__ import annotations

from app_context_bundle_cache_alias_callback_support import (
    patch_bundle_cache_alias_callback,
)
from app_context_bundle_cache_alias_storage_support import (
    patch_bundle_cache_alias_storage,
)

def patch_bundle_cache_alias_build(monkeypatch, captured: dict[str, object] | None = None):
    patch_bundle_cache_alias_storage(monkeypatch, captured)
    patch_bundle_cache_alias_callback(monkeypatch)
