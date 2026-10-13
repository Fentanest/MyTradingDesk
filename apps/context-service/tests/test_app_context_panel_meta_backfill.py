from __future__ import annotations

from app_context_panel_meta_test_support import fetch_panel_meta_payload


def test_panel_endpoint_backfills_meta_for_legacy_cached_panels(monkeypatch):
    payload = fetch_panel_meta_payload(
        monkeypatch,
        path="/api/context/kr/005930/company-overview",
        panel_key="company_overview",
        panel_payload={
            "kind": "company_overview",
            "title": "종목 개요",
            "markdown": "### Company\n첫 문단\n- 첫 항목",
            "status": "ok",
            "sections": [
                {
                    "title": "Company",
                    "paragraphs": ["첫 문단"],
                    "items": ["첫 항목"],
                }
            ],
        },
        source_timings_ms={"company_overview": 12},
    )
    assert payload["meta"]["summary"] == "첫 문단"
    assert payload["meta"]["item_count"] == 1
    assert payload["meta"]["section_count"] == 1
    assert payload["cache_ttl_seconds"] == 900
    assert payload["sources"][0]["source"] == "OpenDART 회사개요"
    assert payload["sources"][0]["status"] == "ok"
