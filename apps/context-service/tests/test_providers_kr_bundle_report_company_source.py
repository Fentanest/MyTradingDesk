from __future__ import annotations

from service.providers import kr as kr_provider

from kr_bundle_reports_test_support import stub_kr_reports_scope


def test_build_kr_bundle_enriches_report_entries_with_company_and_source(monkeypatch):
    stub_kr_reports_scope(
        monkeypatch,
        broker_reports=(
            "### 내부는 태풍, 외부는 폭풍\n"
            "- Broker: 미래에셋증권\n"
            "- Date: 26.05.21\n"
            "- PDF: https://stock.pstatic.net/stock-research/company/sample.pdf\n"
            "- Original-text excerpt: 메모\n"
        ),
    )

    bundle = kr_provider.build_kr_bundle("005930", "2026-05-23", scope="reports")

    entry = bundle["panels"]["broker_reports"]["meta"]["report_entries"][0]
    assert entry["company"] == "삼성전자(주)"
    assert entry["source"] == "Naver 증권사 리포트"
