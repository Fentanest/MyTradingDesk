from __future__ import annotations

from app_context_panel_meta_test_support import fetch_panel_meta_payload


def test_panel_endpoint_normalizes_legacy_source_labels(monkeypatch):
    payload = fetch_panel_meta_payload(
        monkeypatch,
        path="/api/context/kr/005930/company-overview",
        panel_key="company_overview",
        panel_payload={
            "kind": "company_overview",
            "title": "종목 개요",
            "markdown": "### Company\n첫 문단",
            "status": "ok",
            "sections": [{"title": "Company", "paragraphs": ["첫 문단"], "items": []}],
            "sources": [
                {
                    "source": "OpenDART company overview",
                    "status": "ok",
                    "reliability_tier": "High",
                    "noise_level": "Low",
                    "market_relevance": "High",
                }
            ],
        },
    )
    assert payload["sources"][0]["source"] == "OpenDART 회사개요"
