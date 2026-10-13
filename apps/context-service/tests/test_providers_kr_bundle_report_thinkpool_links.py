from __future__ import annotations

from service.providers import kr as kr_provider

from kr_bundle_reports_test_support import stub_kr_reports_scope


def test_build_kr_bundle_propagates_thinkpool_links_into_report_entries(monkeypatch):
    stub_kr_reports_scope(
        monkeypatch,
        thinkpool_snapshot=(
            "## ThinkPool issue / news / report snapshot for 005930.KS\n"
            "- Link: https://www.thinkpool.com/item/005930\n\n"
            "### 22일 삼성전자, 투신 순매수 상위(3일연속)\n"
            "- Module: 수급 분석\n"
            "- Published: 05/22 18:45\n"
            "- Link: https://www.thinkpool.com/item/005930/trend\n"
            "- Summary: 모듈 요약\n"
        ),
    )

    bundle = kr_provider.build_kr_bundle("005930", "2026-05-23", scope="reports")

    entries = bundle["panels"]["broker_reports"]["meta"]["report_entries"]
    assert entries[0]["title"] == "ThinkPool issue / news / report snapshot for 005930.KS"
    assert entries[0]["link"] == "https://www.thinkpool.com/item/005930"
    assert entries[0]["source"] == "ThinkPool 구조화 시그널"
    assert entries[1]["title"] == "22일 삼성전자, 투신 순매수 상위(3일연속)"
    assert entries[1]["link"] == "https://www.thinkpool.com/item/005930/trend"
    assert entries[1]["published_at"] == "05/22 18:45"
