from __future__ import annotations

from app_context_typed_content_test_support import fetch_typed_content_payload


def test_headlines_endpoint_returns_typed_headline_entries(monkeypatch):
    payload = fetch_typed_content_payload(
        monkeypatch,
        path="/api/context/kr/005930/headlines",
        panel_key="headlines",
        panel_payload={
            "kind": "headlines",
            "title": "헤드라인",
            "markdown": "## 첫 기사\n- Source: 한경비즈니스\n- Published: 2026.05.23 09:04\n- Link: https://example.com/1\n- Body excerpt: 기사 요약",
            "status": "ok",
        },
        source_timings_ms={"domestic_media": 25},
    )
    assert payload["meta"]["headline_entries"][0]["title"] == "첫 기사"
    assert payload["meta"]["headline_entries"][0]["link"] == "https://example.com/1"
    assert payload["meta"]["headline_entries"][0]["link_status"] == "available"
    assert payload["headline_entries"][0]["title"] == "첫 기사"
    assert payload["headline_entries"][0]["link"] == "https://example.com/1"
    assert payload["source_timings_ms"]["domestic_media"] == 25
