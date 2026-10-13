from __future__ import annotations


def patch_bundle_build_history_cache_write(monkeypatch):
    monkeypatch.setattr("service.app.bundle_cache.set", lambda *args, **kwargs: None)
    monkeypatch.setattr("service.app.store_bundle", lambda bundle: None)
