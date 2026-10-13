from __future__ import annotations

from service.providers import kr as kr_provider


def test_build_kr_bundle_exposes_typed_panel_meta(monkeypatch):
    monkeypatch.setattr(kr_provider, "_resolve_company_query", lambda ticker: "삼성전자")
    monkeypatch.setattr(kr_provider, "fetch_naver_finance_company_news", lambda *args, **kwargs: "### 헤드라인\n- headline")
    monkeypatch.setattr(kr_provider, "fetch_naver_stock_discussion", lambda *args, **kwargs: "- retail one")
    monkeypatch.setattr(kr_provider, "fetch_thinkpool_stock_discussion", lambda *args, **kwargs: "- thinkpool one")
    monkeypatch.setattr(kr_provider, "fetch_thinkpool_issue_news_report_snapshot", lambda *args, **kwargs: "### ThinkPool\n- issue")
    monkeypatch.setattr(kr_provider, "fetch_toss_stock_community", lambda *args, **kwargs: "- toss one")
    monkeypatch.setattr(kr_provider, "get_recent_disclosures_dart", lambda *args, **kwargs: "### DART\n- filing")
    monkeypatch.setattr(kr_provider, "fetch_korean_policy_feeds", lambda *args, **kwargs: "### Policy\n- bok")
    monkeypatch.setattr(kr_provider, "fetch_us_kr_macro_linkage", lambda *args, **kwargs: "- us macro linkage")
    monkeypatch.setattr(kr_provider, "get_normalized_insider_activity_dart", lambda *args, **kwargs: "### Insider\n- insider")
    monkeypatch.setattr(
        kr_provider,
        "get_company_overview_dart",
        lambda *args, **kwargs: "### Company\n기업 개요 문단\nCorporation Name: 삼성전자(주)\nEnglish Name: SAMSUNG ELECTRONICS CO,.LTD",
    )
    monkeypatch.setattr(kr_provider, "get_listing_info_krx", lambda *args, **kwargs: "### Listing\n- listing")
    monkeypatch.setattr(kr_provider, "get_financial_statement_details_dart", lambda *args, **kwargs: "### Financials\n- qoq")
    monkeypatch.setattr(kr_provider, "get_recent_periodic_report_body_dart", lambda *args, **kwargs: "### Report\n- commentary")
    monkeypatch.setattr(kr_provider, "get_prioritized_note_sections_dart", lambda *args, **kwargs: "### Notes\n- notes")
    monkeypatch.setattr(kr_provider, "get_broker_reports", lambda *args, **kwargs: "### Broker\n- broker")
    monkeypatch.setattr(kr_provider, "get_earnings_call_transcript", lambda *args, **kwargs: "### Call\n- call")
    monkeypatch.setattr(kr_provider, "get_market_snapshot_krx", lambda *args, **kwargs: "### Flow\n- institutions")
    monkeypatch.setattr(kr_provider, "get_market_microstructure_overview", lambda *args, **kwargs: "### Orderbook\n- queue")

    bundle = kr_provider.build_kr_bundle("005930", "2026-05-23")

    assert bundle["market_summary_cards"]
    meta = bundle["panels"]["company_overview"]["meta"]
    assert meta["section_count"] >= 2
    assert meta["paragraph_count"] >= 1
    assert meta["item_count"] >= 1
    assert meta["summary"] == "기업 개요 문단"
    assert meta["highlights"]
    assert meta["key_facts"][0]["label"] == "Corporation Name"
    assert meta["key_facts"][0]["value"] == "삼성전자(주)"
