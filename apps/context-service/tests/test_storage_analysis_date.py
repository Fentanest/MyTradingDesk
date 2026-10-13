from __future__ import annotations

from service import storage

from storage_test_support import patch_storage_settings, sample_bundle


def test_load_cached_bundle_respects_analysis_date(tmp_path, monkeypatch):
    patch_storage_settings(tmp_path, monkeypatch)

    storage.store_bundle(sample_bundle("2026-05-22"))
    storage.store_bundle(sample_bundle("2026-05-23"))

    prior = storage.load_cached_bundle("kr", "005930", ttl_seconds=60, analysis_date="2026-05-22")
    latest = storage.load_cached_bundle("kr", "005930", ttl_seconds=60, analysis_date="2026-05-23")

    assert prior is not None
    assert latest is not None
    assert prior["analysis_date"] == "2026-05-22"
    assert latest["analysis_date"] == "2026-05-23"
