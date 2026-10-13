from __future__ import annotations

from service.providers.common import build_panel


def build_company_overview_panel_from_key_facts():
    return build_panel(
        "종목 개요",
        (
            "Corporation Name: 삼성전자(주)\n"
            "English Name: SAMSUNG ELECTRONICS CO,.LTD\n"
            "Stock Code: 005930\n"
            "Sector: Information Technology\n"
            "Industry: Semiconductors\n"
        ),
        kind="company_overview",
        status="ok",
    )
