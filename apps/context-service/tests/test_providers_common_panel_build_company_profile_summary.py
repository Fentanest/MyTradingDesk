from __future__ import annotations

from common_panel_build_company_overview_test_support import (
    build_company_overview_panel_from_key_facts,
)


def test_build_panel_builds_company_profile_summary_from_key_facts():
    panel = build_company_overview_panel_from_key_facts()

    profile = panel["meta"]["company_profile"]
    assert profile["name"] == "삼성전자(주)"
    assert profile["ticker"] == "005930"
    assert profile["sector"] == "Information Technology"
    assert panel["meta"]["summary"] == "삼성전자(주) · Information Technology / Semiconductors"
