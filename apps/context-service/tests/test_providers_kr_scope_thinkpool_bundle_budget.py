from __future__ import annotations

from service.providers import kr as kr_provider

from kr_scope_test_support import patch_kr_scope_dependencies


def test_build_kr_bundle_uses_shallower_thinkpool_discussion_limits_for_full_bundle(monkeypatch):
    patch_kr_scope_dependencies(monkeypatch, skip={"fetch_thinkpool_stock_discussion"})

    captured_kwargs: dict[str, object] = {}

    def fake_thinkpool_discussion(*args, **kwargs):
        captured_kwargs.update(kwargs)
        return ""

    monkeypatch.setattr(kr_provider, "fetch_thinkpool_stock_discussion", fake_thinkpool_discussion)

    kr_provider.build_kr_bundle("005930", "2026-05-23", scope="bundle")

    assert captured_kwargs["limit"] == 3
    assert captured_kwargs["detail_limit"] == 0
