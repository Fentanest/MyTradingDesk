from __future__ import annotations

from service.providers import kr as kr_provider


def test_build_kr_bundle_marks_partial_when_one_community_source_fails(monkeypatch):
    monkeypatch.setattr(kr_provider, "resolve_korean_ticker_symbol", lambda ticker, curr_date=None: "005930.KS")
    monkeypatch.setattr(kr_provider, "_resolve_company_query", lambda ticker: "삼성전자")
    monkeypatch.setattr(kr_provider, "fetch_naver_finance_company_news", lambda *args, **kwargs: "- headline")
    monkeypatch.setattr(kr_provider, "fetch_naver_stock_discussion", lambda *args, **kwargs: (_ for _ in ()).throw(RuntimeError("naver timeout")))
    monkeypatch.setattr(kr_provider, "fetch_thinkpool_stock_discussion", lambda *args, **kwargs: "- thinkpool")
    monkeypatch.setattr(kr_provider, "fetch_thinkpool_issue_news_report_snapshot", lambda *args, **kwargs: "- signal")
    monkeypatch.setattr(kr_provider, "fetch_toss_stock_community", lambda *args, **kwargs: "- toss")
    monkeypatch.setattr(kr_provider, "get_recent_disclosures_dart", lambda *args, **kwargs: "- dart")
    monkeypatch.setattr(kr_provider, "fetch_korean_policy_feeds", lambda *args, **kwargs: "- policy")
    monkeypatch.setattr(kr_provider, "fetch_us_kr_macro_linkage", lambda *args, **kwargs: "- us macro linkage")
    monkeypatch.setattr(kr_provider, "get_normalized_insider_activity_dart", lambda *args, **kwargs: "- insider")
    monkeypatch.setattr(kr_provider, "get_company_overview_dart", lambda *args, **kwargs: "- overview")
    monkeypatch.setattr(kr_provider, "get_listing_info_krx", lambda *args, **kwargs: "- listing")
    monkeypatch.setattr(kr_provider, "get_financial_statement_details_dart", lambda *args, **kwargs: "- financials")
    monkeypatch.setattr(kr_provider, "get_recent_periodic_report_body_dart", lambda *args, **kwargs: "- report")
    monkeypatch.setattr(kr_provider, "get_prioritized_note_sections_dart", lambda *args, **kwargs: "- notes")
    monkeypatch.setattr(kr_provider, "get_broker_reports", lambda *args, **kwargs: "- broker")
    monkeypatch.setattr(kr_provider, "get_earnings_call_transcript", lambda *args, **kwargs: "- call")
    monkeypatch.setattr(kr_provider, "get_market_snapshot_krx", lambda *args, **kwargs: "- snapshot")
    monkeypatch.setattr(kr_provider, "get_market_microstructure_overview", lambda *args, **kwargs: "- micro")

    bundle = kr_provider.build_kr_bundle("005930", "2026-05-23")

    assert bundle["status"] == "partial"
    assert bundle["source_status"]["community"] == "partial"
    assert bundle["panels"]["community"]["status"] == "partial"
    assert len(bundle["panels"]["community"]["sources"]) == 3
    assert bundle["panels"]["community"]["sources"][0]["source"] == "Naver 종토방"
    assert bundle["panels"]["community"]["sources"][0]["status"] == "empty"
    assert bundle["panels"]["community"]["sources"][1]["source"] == "ThinkPool 토론"
    assert bundle["panels"]["community"]["sources"][1]["status"] == "ok"
    assert "<naver_stock_discussion unavailable:" not in bundle["panels"]["community"]["markdown"]
    assert bundle["panels"]["community"]["markdown"] == "- thinkpool\n\n- toss"
    assert any("naver_discussion source failed" in warning for warning in bundle["warnings"])
    assert "naver_discussion" in bundle["source_timings_ms"]
