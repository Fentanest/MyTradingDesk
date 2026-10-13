from __future__ import annotations

from app_context_panel_meta_test_support import fetch_panel_meta_payload


def test_panel_endpoint_preserves_provider_enriched_report_entries(monkeypatch):
    payload = fetch_panel_meta_payload(
        monkeypatch,
        path="/api/context/kr/005930/reports",
        panel_key="broker_reports",
        panel_payload={
            "kind": "broker_reports",
            "title": "증권사 리포트",
            "markdown": (
                "### 내부는 태풍, 외부는 폭풍\n"
                "- Broker: 미래에셋증권\n"
                "- Date: 26.05.21\n"
            ),
            "status": "ok",
            "meta": {
                "summary": "내부는 태풍, 외부는 폭풍",
                "report_entries": [
                    {
                        "title": "내부는 태풍, 외부는 폭풍",
                        "company": "삼성전자(주)",
                        "broker": "미래에셋증권",
                        "published_at": "26.05.21",
                        "source": "Naver 증권사 리포트",
                        "excerpt": "메모",
                    }
                ],
            },
        },
        source_status={"reports": "ok"},
    )
    entry = payload["meta"]["report_entries"][0]
    assert entry["company"] == "삼성전자(주)"
    assert entry["broker"] == "미래에셋증권"
    assert entry["source"] == "Naver 증권사 리포트"
    assert payload["report_entries"][0]["company"] == "삼성전자(주)"
    assert payload["report_entries"][0]["broker"] == "미래에셋증권"
