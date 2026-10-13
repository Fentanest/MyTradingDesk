from __future__ import annotations

from service.providers.common import build_panel


def build_official_filings_panel():
    return build_panel(
        "공시 / 원문",
        (
            "### Official SEC filing body snapshot for NVDA\n"
            "- Form: 10-Q\n"
            "- Filing date: 2026-05-22\n"
            "- Accession no: 000000-26-000001\n"
            "- Source: https://sec.example.com/filing\n"
            "\n"
            "### OpenDART recent disclosures\n"
            "- Receipt date: 2026-05-21\n"
            "- Receipt no: 20260521000123\n"
            "- Link: https://dart.example.com/filing\n"
            "- 반도체 CAPEX 공시\n"
        ),
        kind="official_filings",
        status="ok",
    )
