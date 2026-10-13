from __future__ import annotations

from app_context_panel_meta_test_support import fetch_panel_meta_payload


def test_panel_endpoint_recomputes_stale_meta_for_cached_panels(monkeypatch):
    payload = fetch_panel_meta_payload(
        monkeypatch,
        path="/api/context/kr/005930/reports",
        panel_key="broker_reports",
        panel_payload={
            "kind": "broker_reports",
            "title": "증권사 리포트",
            "markdown": "### Snapshot\nMarket context: 코스피 / 전기전자\n180",
            "status": "ok",
            "sections": [
                {
                    "title": "Snapshot",
                    "paragraphs": ["180", "Market context: 코스피 / 전기전자"],
                    "items": [],
                }
            ],
            "meta": {
                "summary": "180",
                "highlights": ["180"],
                "section_count": 99,
                "paragraph_count": 99,
                "item_count": 99,
            },
        },
        source_timings_ms={"broker_reports": 18},
    )
    assert payload["meta"]["summary"] == "Market context: 코스피 / 전기전자"
    assert payload["meta"]["paragraph_count"] == 2
    assert payload["meta"]["section_count"] == 1
