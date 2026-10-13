from __future__ import annotations

from common_panel_meta_section_title_test_support import (
    build_official_filings_panel_with_numbered_subheading,
)


def test_build_panel_meta_prefers_first_section_title_over_numbered_subheading():
    panel = build_official_filings_panel_with_numbered_subheading()

    assert panel["meta"]["summary"] == "주식등의대량보유상황보고서(일반) (company: 삼성전자)"
