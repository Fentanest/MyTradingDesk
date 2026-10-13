from __future__ import annotations

from service.providers import kr as kr_provider


def test_build_kr_bundle_company_overview_scope_skips_heavy_sources(monkeypatch):
    calls: list[str] = []

    monkeypatch.setattr(kr_provider, "resolve_korean_ticker_symbol", lambda ticker, curr_date=None: "005930.KS")
    monkeypatch.setattr(kr_provider, "_resolve_company_query", lambda ticker: "삼성전자")
    monkeypatch.setattr(kr_provider, "get_company_overview_dart", lambda *args, **kwargs: calls.append("company_overview") or "- overview")
    monkeypatch.setattr(kr_provider, "get_listing_info_krx", lambda *args, **kwargs: calls.append("listing_info") or "- listing")
    monkeypatch.setattr(
        kr_provider,
        "get_financial_statement_details_dart",
        lambda *args, **kwargs: (_ for _ in ()).throw(AssertionError("financials should not run")),
    )
    monkeypatch.setattr(
        kr_provider,
        "get_recent_periodic_report_body_dart",
        lambda *args, **kwargs: (_ for _ in ()).throw(AssertionError("official report should not run")),
    )
    monkeypatch.setattr(
        kr_provider,
        "fetch_naver_finance_company_news",
        lambda *args, **kwargs: (_ for _ in ()).throw(AssertionError("news should not run")),
    )

    bundle = kr_provider.build_kr_bundle("005930", "2026-05-23", scope="company_overview")

    assert bundle["scope"] == "company_overview"
    assert bundle["status"] == "ok"
    assert bundle["panels"]["company_overview"]["status"] == "ok"
    assert calls == ["company_overview", "listing_info"]
