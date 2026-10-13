from __future__ import annotations

from service.providers import kr as kr_provider

from kr_scope_test_support import patch_kr_scope_dependencies


def test_build_kr_bundle_uses_lighter_policy_feed_kwargs(monkeypatch):
    patch_kr_scope_dependencies(monkeypatch)
    monkeypatch.setattr(kr_provider, "get_domestic_price_snapshot_ls", lambda *args, **kwargs: "")

    captured_kwargs: dict[str, object] = {}

    def fake_policy_feed(*args, **kwargs):
        captured_kwargs.update(kwargs)
        return ""

    monkeypatch.setattr(kr_provider, "fetch_korean_policy_feeds", fake_policy_feed)

    kr_provider.build_kr_bundle("005930", "2026-05-23", scope="bundle")

    assert captured_kwargs["limit_per_source"] == 1
    assert captured_kwargs["include_ecos"] is False
    assert captured_kwargs["include_motie"] is False
    assert captured_kwargs["source_timeout_seconds"] == 2.5
    assert captured_kwargs["allow_secondary_urls"] is False
