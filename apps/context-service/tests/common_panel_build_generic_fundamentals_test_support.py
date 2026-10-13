from __future__ import annotations

from service.providers.common import build_panel


def build_company_overview_panel_from_generic_fundamentals():
    return build_panel(
        "종목 개요",
        (
            "# Company Fundamentals for NVDA\n"
            "Name: NVIDIA Corporation\n"
            "Sector: Technology\n"
            "Industry: Semiconductors\n"
        ),
        kind="company_overview",
        status="ok",
    )
