from __future__ import annotations

from common_panel_build_company_overview_test_support import (
    build_company_overview_panel_from_generic_fundamentals,
)


def test_build_panel_rewrites_generic_company_fundamentals_summary():
    panel = build_company_overview_panel_from_generic_fundamentals()

    assert panel["meta"]["company_profile"]["name"] == "NVIDIA Corporation"
    assert panel["meta"]["summary"] == "NVIDIA Corporation · Technology / Semiconductors"
