from __future__ import annotations

from service.providers import kr as kr_provider

from kr_scope_test_support import patch_kr_scope_dependencies


def test_build_kr_macro_scope_keeps_full_policy_feed_kwargs(monkeypatch):
    patch_kr_scope_dependencies(monkeypatch)
    monkeypatch.setattr(kr_provider, "get_domestic_price_snapshot_ls", lambda *args, **kwargs: "")

    captured_kwargs: dict[str, object] = {}

    def fake_policy_feed(*args, **kwargs):
        captured_kwargs.update(kwargs)
        return ""

    monkeypatch.setattr(kr_provider, "fetch_korean_policy_feeds", fake_policy_feed)

    kr_provider.build_kr_bundle("005930", "2026-05-23", scope="macro")

    assert captured_kwargs["limit_per_source"] == 4
    assert captured_kwargs["include_ecos"] is True
    assert captured_kwargs["include_motie"] is True
    assert captured_kwargs["source_timeout_seconds"] == 4.5
    assert captured_kwargs["allow_secondary_urls"] is True
