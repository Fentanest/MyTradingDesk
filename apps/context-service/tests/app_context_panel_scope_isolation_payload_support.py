from __future__ import annotations


def build_company_overview_bundle_payload(
    *,
    market: str,
    scope: str,
):
    return {
        "status": "ok",
        "scope": scope,
        "market": market,
        "warnings": [],
        "source_timings_ms": {},
        "panels": {
            "company_overview": {
                "kind": "company_overview",
                "title": "종목 개요",
                "markdown": "### Company\n첫 문단",
                "status": "ok",
                "sections": [
                    {"title": "Company", "paragraphs": ["첫 문단"], "items": []}
                ],
            }
        },
    }
