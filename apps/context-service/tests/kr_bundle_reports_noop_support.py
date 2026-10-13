from __future__ import annotations

from service.providers import kr as kr_provider


def install_kr_reports_noop_fakes(monkeypatch) -> None:
    monkeypatch.setattr(kr_provider, "fetch_naver_finance_company_news", lambda *args, **kwargs: "")
    monkeypatch.setattr(kr_provider, "fetch_naver_stock_discussion", lambda *args, **kwargs: "")
    monkeypatch.setattr(kr_provider, "fetch_thinkpool_stock_discussion", lambda *args, **kwargs: "")
    monkeypatch.setattr(kr_provider, "fetch_toss_stock_community", lambda *args, **kwargs: "")
    monkeypatch.setattr(kr_provider, "get_recent_disclosures_dart", lambda *args, **kwargs: "")
    monkeypatch.setattr(kr_provider, "fetch_korean_policy_feeds", lambda *args, **kwargs: "")
    monkeypatch.setattr(kr_provider, "get_normalized_insider_activity_dart", lambda *args, **kwargs: "")
    monkeypatch.setattr(kr_provider, "get_listing_info_krx", lambda *args, **kwargs: "")
    monkeypatch.setattr(kr_provider, "get_financial_statement_details_dart", lambda *args, **kwargs: "")
    monkeypatch.setattr(kr_provider, "get_recent_periodic_report_body_dart", lambda *args, **kwargs: "")
    monkeypatch.setattr(kr_provider, "get_prioritized_note_sections_dart", lambda *args, **kwargs: "")
    monkeypatch.setattr(kr_provider, "get_market_snapshot_krx", lambda *args, **kwargs: "")
    monkeypatch.setattr(kr_provider, "get_market_microstructure_overview", lambda *args, **kwargs: "")
