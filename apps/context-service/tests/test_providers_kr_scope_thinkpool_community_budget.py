from __future__ import annotations

from service.providers import kr as kr_provider

from kr_scope_test_support import patch_kr_scope_dependencies


def test_build_kr_community_scope_uses_full_thinkpool_discussion_limits(monkeypatch):
    patch_kr_scope_dependencies(monkeypatch, skip={"fetch_thinkpool_stock_discussion"})

    captured_kwargs: dict[str, object] = {}

    def fake_thinkpool_discussion(*args, **kwargs):
        captured_kwargs.update(kwargs)
        return ""

    monkeypatch.setattr(kr_provider, "fetch_thinkpool_stock_discussion", fake_thinkpool_discussion)

    kr_provider.build_kr_bundle("005930", "2026-05-23", scope="community")

    assert captured_kwargs["limit"] == 6
    assert captured_kwargs["detail_limit"] == 4
