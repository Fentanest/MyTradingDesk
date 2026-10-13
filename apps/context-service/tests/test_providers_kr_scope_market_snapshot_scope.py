from __future__ import annotations

from service.providers import kr as kr_provider

from kr_scope_test_support import patch_kr_scope_dependencies


def test_build_kr_market_scope_keeps_full_market_snapshot_candidate_limit(monkeypatch):
    patch_kr_scope_dependencies(monkeypatch)
    monkeypatch.setattr(kr_provider, "get_domestic_price_snapshot_ls", lambda *args, **kwargs: "")

    captured_kwargs: dict[str, object] = {}

    def fake_market_snapshot(*args, **kwargs):
        captured_kwargs.update(kwargs)
        return ""

    monkeypatch.setattr(kr_provider, "get_market_snapshot_krx", fake_market_snapshot)

    kr_provider.build_kr_bundle("005930", "2026-05-23", scope="market")

    assert captured_kwargs["candidate_limit"] is None
    assert captured_kwargs["request_timeout_seconds"] == 8.0
