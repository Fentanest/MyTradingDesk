from __future__ import annotations

from service import storage

from storage_test_support import patch_storage_settings, sample_bundle


def test_load_cached_bundle_separates_scope(tmp_path, monkeypatch):
    patch_storage_settings(tmp_path, monkeypatch)

    storage.store_bundle(sample_bundle("2026-05-23", scope="bundle"))
    storage.store_bundle(sample_bundle("2026-05-23", scope="financials"))

    full_bundle = storage.load_cached_bundle("kr", "005930", ttl_seconds=60, analysis_date="2026-05-23")
    scoped_bundle = storage.load_cached_bundle(
        "kr",
        "005930",
        ttl_seconds=60,
        analysis_date="2026-05-23",
        scope="financials",
    )

    assert full_bundle is not None
    assert scoped_bundle is not None
    assert full_bundle["scope"] == "bundle"
    assert scoped_bundle["scope"] == "financials"
