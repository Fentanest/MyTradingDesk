from __future__ import annotations

from common_scope_guardrails_test_support import build_company_overview_scope_bundle


def test_build_kr_bundle_company_overview_scope_skips_heavy_sources(monkeypatch):
    bundle, calls = build_company_overview_scope_bundle(monkeypatch)

    assert bundle["scope"] == "company_overview"
    assert bundle["status"] == "ok"
    assert bundle["panels"]["company_overview"]["status"] == "ok"
    assert calls == ["company_overview", "listing_info"]
