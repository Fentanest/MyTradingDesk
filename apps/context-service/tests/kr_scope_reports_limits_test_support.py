from __future__ import annotations

from kr_scope_test_support import patch_kr_scope_dependencies


def patch_kr_scope_bundle_dependencies(monkeypatch) -> None:
    patch_kr_scope_dependencies(monkeypatch)
