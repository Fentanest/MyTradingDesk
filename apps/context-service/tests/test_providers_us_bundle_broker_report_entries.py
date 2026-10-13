from __future__ import annotations

from service.providers import us as us_provider


def test_build_us_bundle_enriches_report_entries_with_company_and_source(monkeypatch):
    monkeypatch.setattr(us_provider, "get_news_yfinance", lambda *args, **kwargs: "")
    monkeypatch.setattr(us_provider, "get_global_news_yfinance", lambda *args, **kwargs: "")
    monkeypatch.setattr(us_provider, "fetch_stocktwits_messages", lambda *args, **kwargs: "")
    monkeypatch.setattr(us_provider, "fetch_reddit_posts", lambda *args, **kwargs: "")
    monkeypatch.setattr(us_provider, "get_financial_statement_details_sec", lambda *args, **kwargs: "")
    monkeypatch.setattr(us_provider, "get_official_filing_body", lambda *args, **kwargs: "")
    monkeypatch.setattr(us_provider, "get_official_note_sections", lambda *args, **kwargs: "")
    monkeypatch.setattr(
        us_provider,
        "get_broker_reports",
        lambda *args, **kwargs: (
            "### Recommendation rows\n"
            "- Broker: Tigress Financial\n"
            "- Original-text excerpt: analyst summary\n"
        ),
    )
    monkeypatch.setattr(us_provider, "get_fundamentals", lambda *args, **kwargs: "")
    monkeypatch.setattr(us_provider, "get_market_microstructure_overview", lambda *args, **kwargs: "")

    bundle = us_provider.build_us_bundle("AAPL", "2026-05-23", scope="reports")

    entry = bundle["panels"]["broker_reports"]["meta"]["report_entries"][0]
    assert entry["company"] == "AAPL"
    assert entry["source"] == "브로커 코멘터리 다이제스트"
