from __future__ import annotations

from service.providers import kr as kr_provider

from kr_scope_test_support import patch_kr_scope_dependencies


def test_build_kr_bundle_uses_ls_snapshot_without_krx_daily_request(monkeypatch):
    patch_kr_scope_dependencies(monkeypatch)

    called = {"ls": 0, "krx": 0}

    def fake_ls(*args, **kwargs):
        called["ls"] += 1
        return "## LS current price snapshot"

    def fake_krx(*args, **kwargs):
        called["krx"] += 1
        return "## KRX Daily Trading Snapshot"

    monkeypatch.setattr(kr_provider, "get_domestic_price_snapshot_ls", fake_ls)
    monkeypatch.setattr(kr_provider, "get_market_snapshot_krx", fake_krx)

    bundle = kr_provider.build_kr_bundle("005930", "2026-05-23", scope="bundle")

    assert called == {"ls": 1, "krx": 0}
    assert "LS current price snapshot" in bundle["analyst_blocks"]["market"]["official_snapshot_block"]
