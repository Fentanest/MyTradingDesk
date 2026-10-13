from __future__ import annotations

from service.providers import us as us_provider

from us_bundle_financials_test_support import patch_forbid_nonfinancial_us_bundle_sources


def test_build_us_bundle_financials_scope_skips_news_sources(monkeypatch):
    calls: list[str] = []

    patch_forbid_nonfinancial_us_bundle_sources(monkeypatch)
    monkeypatch.setattr(
        us_provider,
        "get_financial_statement_details_sec",
        lambda *args, **kwargs: calls.append("financials") or "### SEC FS\n- yoy",
    )
    monkeypatch.setattr(us_provider, "fetch_insider_activity", lambda *args, **kwargs: "")
    monkeypatch.setattr(us_provider, "fetch_alt_data", lambda *args, **kwargs: "")
    monkeypatch.setattr(us_provider, "build_statement_history_groups", lambda *args, **kwargs: [])

    bundle = us_provider.build_us_bundle("NVDA", "2026-05-23", scope="financials")

    assert bundle["scope"] == "financials"
    assert bundle["status"] == "ok"
    assert bundle["panels"]["financials"]["status"] == "ok"
    assert calls == ["financials"]
