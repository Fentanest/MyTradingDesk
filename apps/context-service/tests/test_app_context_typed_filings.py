from __future__ import annotations

from app_context_typed_content_test_support import fetch_typed_content_payload


def test_official_endpoint_surfaces_top_level_filing_entries(monkeypatch):
    payload = fetch_typed_content_payload(
        monkeypatch,
        path="/api/context/kr/005930/official",
        panel_key="official_filings",
        panel_payload={
            "kind": "official_filings",
            "title": "공시",
            "markdown": "## OpenDART periodic-report body snapshot for 005930.KS\n- Report: 분기보고서 (2026.03)",
            "status": "ok",
            "meta": {
                "filing_entries": [
                    {
                        "title": "OpenDART periodic-report body snapshot for 005930.KS",
                        "form": "분기보고서",
                        "filed_at": "2026-05-15",
                        "accession_no": "20260515002181",
                        "source": "OpenDART 공시",
                    }
                ]
            },
        },
    )
    assert payload["meta"]["filing_entries"][0]["form"] == "분기보고서"
    assert payload["filing_entries"][0]["form"] == "분기보고서"
    assert payload["filing_entries"][0]["source"] == "OpenDART 공시"
