from __future__ import annotations

from app_context_bundle_cache_alias_load_support import (
    load_bundle_for_canonical_kr_cache_key,
)


def test_load_or_build_bundle_uses_canonical_kr_cache_key(monkeypatch):
    captured: dict[str, object] = {}

    load_bundle_for_canonical_kr_cache_key(monkeypatch, captured)

    assert captured["cache_key"] == "kr:005930:2026-05-23:company_overview"
