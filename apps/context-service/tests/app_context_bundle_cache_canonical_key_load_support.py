from __future__ import annotations

from service.app import _load_or_build_bundle

from app_context_bundle_cache_alias_test_support import patch_bundle_cache_alias_build


def load_bundle_for_canonical_kr_cache_key(monkeypatch, captured: dict[str, object]):
    patch_bundle_cache_alias_build(monkeypatch, captured)
    monkeypatch.setattr("service.app.store_bundle", lambda bundle: None)
    _load_or_build_bundle(
        "kr",
        "A005930",
        "2026-05-23",
        force_refresh=True,
        scope="company_overview",
    )
