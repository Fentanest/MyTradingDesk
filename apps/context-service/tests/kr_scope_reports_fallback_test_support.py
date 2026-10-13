from __future__ import annotations

from kr_scope_test_support import patch_kr_scope_dependencies


def install_empty_kr_bundle_report_fakes(monkeypatch):
    patch_kr_scope_dependencies(monkeypatch)
