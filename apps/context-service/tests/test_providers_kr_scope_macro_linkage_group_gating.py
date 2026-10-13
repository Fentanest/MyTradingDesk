from __future__ import annotations

from service.providers import kr as kr_provider

from kr_macro_linkage_scope_support import patch_kr_macro_linkage_scope_dependencies


def test_us_macro_linkage_runs_only_for_scopes_that_include_the_news_group(monkeypatch):
    calls: list[str] = []

    def record(*args, **kwargs):
        calls.append(str(kwargs.get("analysis_date")))
        return ""

    patch_kr_macro_linkage_scope_dependencies(monkeypatch, skip={"fetch_us_kr_macro_linkage"})
    monkeypatch.setattr(kr_provider, "fetch_us_kr_macro_linkage", record)

    kr_provider.build_kr_bundle("005930", "2026-05-23", scope="market")
    assert calls == []

    kr_provider.build_kr_bundle("005930", "2026-05-23", scope="headlines")
    assert calls == ["2026-05-23"]
