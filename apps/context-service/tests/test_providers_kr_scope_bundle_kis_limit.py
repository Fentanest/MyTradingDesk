from __future__ import annotations

from service.providers import kr as kr_provider

from kr_scope_test_support import patch_kr_scope_dependencies


def test_build_kr_bundle_uses_one_ls_snapshot_instead_of_krx_daily_snapshot(monkeypatch):
    patch_kr_scope_dependencies(monkeypatch)

    captured = {"ls": 0, "krx": 0}

    def fake_ls_snapshot(*args, **kwargs):
        captured["ls"] += 1
        return ""

    def fake_krx_snapshot(*args, **kwargs):
        captured["krx"] += 1
        return ""

    monkeypatch.setattr(kr_provider, "get_domestic_price_snapshot_ls", fake_ls_snapshot)
    monkeypatch.setattr(kr_provider, "get_market_snapshot_krx", fake_krx_snapshot)

    kr_provider.build_kr_bundle("005930", "2026-05-23", scope="bundle")

    assert captured == {"ls": 1, "krx": 0}
