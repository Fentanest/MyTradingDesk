from __future__ import annotations


def patch_bundle_cache_alias_storage(
    monkeypatch,
    captured: dict[str, object] | None = None,
):
    monkeypatch.setattr("service.app.bundle_cache.get", lambda *args, **kwargs: None)
    monkeypatch.setattr(
        "service.app.bundle_cache.set",
        lambda key, payload: captured is not None and captured.setdefault("cache_key", key),
    )
    monkeypatch.setattr("service.app.load_cached_bundle", lambda *args, **kwargs: None)
    monkeypatch.setattr("service.app.load_latest_bundle", lambda *args, **kwargs: None)
