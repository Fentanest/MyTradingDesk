from __future__ import annotations

from service.providers import kr as kr_provider


def test_build_kr_bundle_includes_plan_metadata(monkeypatch):
    monkeypatch.setattr(kr_provider, "_resolve_company_query", lambda ticker: "삼성전자")
    monkeypatch.setattr(kr_provider, "fetch_naver_finance_company_news", lambda *args, **kwargs: "- [2026-05-23] headline")
    monkeypatch.setattr(kr_provider, "fetch_naver_stock_discussion", lambda *args, **kwargs: "- retail one")
    monkeypatch.setattr(kr_provider, "fetch_thinkpool_stock_discussion", lambda *args, **kwargs: "- thinkpool one")
    monkeypatch.setattr(kr_provider, "fetch_thinkpool_issue_news_report_snapshot", lambda *args, **kwargs: "### ThinkPool\n- issue")
    monkeypatch.setattr(kr_provider, "fetch_toss_stock_community", lambda *args, **kwargs: "- toss one")
    monkeypatch.setattr(kr_provider, "get_recent_disclosures_dart", lambda *args, **kwargs: "### DART\n- filing")
    monkeypatch.setattr(kr_provider, "fetch_korean_policy_feeds", lambda *args, **kwargs: "### Policy\n- bok")
    monkeypatch.setattr(kr_provider, "fetch_us_kr_macro_linkage", lambda *args, **kwargs: "- us macro linkage")
    monkeypatch.setattr(kr_provider, "get_normalized_insider_activity_dart", lambda *args, **kwargs: "### Insider\n- insider")
    monkeypatch.setattr(kr_provider, "get_company_overview_dart", lambda *args, **kwargs: "### Company\n- overview")
    monkeypatch.setattr(kr_provider, "get_listing_info_krx", lambda *args, **kwargs: "### Listing\n- listing")
    monkeypatch.setattr(kr_provider, "get_financial_statement_details_dart", lambda *args, **kwargs: "### Financials\n- qoq")
    monkeypatch.setattr(kr_provider, "get_recent_periodic_report_body_dart", lambda *args, **kwargs: "### Report\n- commentary")
    monkeypatch.setattr(kr_provider, "get_prioritized_note_sections_dart", lambda *args, **kwargs: "### Notes\n- notes")
    monkeypatch.setattr(kr_provider, "get_broker_reports", lambda *args, **kwargs: "### Broker\n- broker")
    monkeypatch.setattr(kr_provider, "get_earnings_call_transcript", lambda *args, **kwargs: "### Call\n- call")
    monkeypatch.setattr(kr_provider, "get_market_snapshot_krx", lambda *args, **kwargs: "### Flow\n- institutions")
    monkeypatch.setattr(
        kr_provider,
        "get_market_microstructure_overview",
        lambda *args, **kwargs: (
            "## Full 10-level order-book snapshot\n\n- queue\n\n"
            "## Official KIS short-selling / securities-lending summary\n\n- official short\n\n"
            "## Korean institutional flow\n\n- net buy"
        ),
    )

    bundle = kr_provider.build_kr_bundle("005930", "2026-05-23")

    # 호가창은 애널리스트 번들에서 의도적으로 제외한다(데스크 카드에는 남는다).
    assert "orderbook_summary" not in bundle["analyst_blocks"]["market"]
    assert bundle["analyst_blocks"]["market"]["microstructure_block"]
    assert bundle["analyst_blocks"]["market"]["institutional_flow_summary"]
    assert "official short" in bundle["analyst_blocks"]["market"]["short_loan_summary"]
    assert bundle["analyst_blocks"]["sentiment"]["sources"][0]["reliability_tier"] == "High"
    assert bundle["analyst_blocks"]["news"]["company_catalysts"]
    assert bundle["analyst_blocks"]["fundamentals"]["latest_statement_set"]
    assert bundle["analyst_blocks"]["fundamentals"]["note_highlights"]
    assert bundle["source_timings_ms"]["domestic_media"] >= 1
    assert bundle["source_timings_ms"]["market_snapshot"] >= 1
