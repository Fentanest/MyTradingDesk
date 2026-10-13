from __future__ import annotations

from service.providers import us as us_provider

from us_bundle_contract_test_support import install_us_bundle_contract_fakes


def test_build_us_bundle_includes_plan_metadata(monkeypatch):
    install_us_bundle_contract_fakes(monkeypatch)

    bundle = us_provider.build_us_bundle("NVDA", "2026-05-23")

    assert bundle["analyst_blocks"]["market"]["derivatives_summary"]
    assert bundle["market_summary_cards"]
    assert bundle["analyst_blocks"]["sentiment"]["sources"][2]["source"] == "StockTwits"
    assert bundle["analyst_blocks"]["news"]["macro_catalysts"]
    assert bundle["analyst_blocks"]["fundamentals"]["broker_report_digest"]
    assert bundle["panels"]["official_filings"]["status"] == "ok"
    assert bundle["panels"]["company_overview"]["meta"]["section_count"] >= 1
    assert bundle["panels"]["company_overview"]["meta"]["summary"] == "company"
    assert bundle["panels"]["company_overview"]["meta"]["key_facts"] == []
    assert (
        bundle["panels"]["company_overview"]["sources"][0]["source"]
        == "Finnhub company profile2 + metric"
    )
    assert bundle["requested_ticker"] == "NVDA"
    assert bundle["normalized_ticker"] == "NVDA"
    assert bundle["company_query"] == "NVDA"
    assert bundle["overview"]["requested_ticker"] == "NVDA"
    assert bundle["overview"]["normalized_ticker"] == "NVDA"
    assert bundle["overview"]["company_query"] == "NVDA"
    assert bundle["source_timings_ms"]["company_news"] >= 1
    assert bundle["source_timings_ms"]["stocktwits"] >= 1
