from __future__ import annotations


def patch_bundle_build_history_cache_read(monkeypatch):
    monkeypatch.setattr("service.app.bundle_cache.get", lambda *args, **kwargs: None)
    monkeypatch.setattr("service.app.load_cached_bundle", lambda *args, **kwargs: None)
    monkeypatch.setattr("service.app.load_latest_bundle", lambda *args, **kwargs: None)
