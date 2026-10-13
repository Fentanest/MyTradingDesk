from __future__ import annotations

from service.providers import kr as kr_provider

from kr_scope_test_support import patch_kr_scope_dependencies


def test_build_kr_bundle_uses_shallower_domestic_news_body_limit_for_full_bundle(monkeypatch):
    patch_kr_scope_dependencies(monkeypatch, skip={"fetch_naver_finance_company_news"})

    captured_kwargs: dict[str, object] = {}

    def fake_domestic_media(*args, **kwargs):
        captured_kwargs.update(kwargs)
        return ""

    monkeypatch.setattr(kr_provider, "fetch_naver_finance_company_news", fake_domestic_media)

    kr_provider.build_kr_bundle("005930", "2026-05-23", scope="bundle")

    assert captured_kwargs["limit"] == 5
    assert captured_kwargs["body_fetch_limit"] == 0
    assert captured_kwargs["list_timeout_seconds"] == 3.5
