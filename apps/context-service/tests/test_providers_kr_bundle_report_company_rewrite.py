from __future__ import annotations

from service.providers import kr as kr_provider

from kr_bundle_reports_test_support import stub_kr_reports_scope


def test_build_kr_bundle_rewrites_ticker_only_report_company_to_official_name(monkeypatch):
    stub_kr_reports_scope(
        monkeypatch,
        thinkpool_snapshot="### ThinkPool issue / news / report snapshot for 005930.KS\n- headline",
    )

    monkeypatch.setattr(kr_provider, "resolve_korean_ticker_symbol", lambda t, d=None: "005930.KS")

    bundle = kr_provider.build_kr_bundle("005930", "2026-05-23", scope="reports")

    entry = bundle["panels"]["broker_reports"]["meta"]["report_entries"][0]
    assert entry["company"] == "삼성전자(주)"
    assert entry["source"] == "ThinkPool 구조화 시그널"
