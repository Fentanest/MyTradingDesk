from __future__ import annotations

from service.app import _load_or_build_bundle

from app_context_bundle_cache_alias_test_support import patch_bundle_cache_alias_build


def load_bundle_with_requested_alias_capture(monkeypatch, captured: dict[str, object]):
    patch_bundle_cache_alias_build(monkeypatch)

    def fake_store(bundle):
        captured["stored_ticker"] = bundle["ticker"]
        captured["stored_requested_ticker"] = bundle["requested_ticker"]
        captured["stored_overview_requested_ticker"] = bundle["overview"]["requested_ticker"]

    monkeypatch.setattr("service.app.store_bundle", fake_store)
    return _load_or_build_bundle(
        "kr",
        "A005930",
        "2026-05-23",
        force_refresh=True,
        scope="company_overview",
    )
