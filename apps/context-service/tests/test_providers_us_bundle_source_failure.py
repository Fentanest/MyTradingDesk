from __future__ import annotations

from service.providers import us as us_provider

from us_bundle_contract_test_support import install_us_bundle_contract_fakes


def test_build_us_bundle_marks_error_for_single_source_failure(monkeypatch):
    install_us_bundle_contract_fakes(monkeypatch)
    monkeypatch.setattr(
        us_provider,
        "get_news_yfinance",
        lambda *args, **kwargs: (_ for _ in ()).throw(RuntimeError("news timeout")),
    )
    monkeypatch.setattr(us_provider, "get_global_news_yfinance", lambda *args, **kwargs: "")

    bundle = us_provider.build_us_bundle("NVDA", "2026-05-23")

    assert bundle["status"] == "partial"
    assert bundle["source_status"]["news"] == "partial"
    assert bundle["panels"]["headlines"]["status"] == "partial"
    assert len(bundle["panels"]["headlines"]["sources"]) == 3
    assert bundle["panels"]["headlines"]["sources"][0]["source"] == "Finnhub company news"
    assert bundle["panels"]["headlines"]["sources"][0]["status"] == "empty"
    assert bundle["panels"]["headlines"]["sources"][1]["source"] == "Finnhub global news"
    assert "<news_yfinance unavailable:" not in bundle["panels"]["headlines"]["markdown"]
    assert bundle["panels"]["headlines"]["markdown"] == ""
    assert any("company_news source failed" in warning for warning in bundle["warnings"])
    assert "company_news" in bundle["source_timings_ms"]
