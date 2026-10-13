from __future__ import annotations

from app_context_bundle_cache_alias_payload_support import (
    build_fake_bundle_cache_alias_payload,
)


def patch_bundle_cache_alias_callback(monkeypatch):
    monkeypatch.setattr(
        "service.app._build_bundle",
        lambda market, ticker, analysis_date, scope: build_fake_bundle_cache_alias_payload(
            market,
            ticker,
            analysis_date,
            scope,
        ),
    )
