from __future__ import annotations

from common_panel_build_financials_test_support import build_financials_panel_from_csv_fallback
from service.providers.common import build_panel


def test_build_panel_extracts_statement_groups_from_csv_fallback():
    panel = build_financials_panel_from_csv_fallback()

    groups = panel["meta"]["statement_groups"]
    assert groups[0]["statement"] == "Income Statement (quarterly)"
    assert groups[0]["metrics"][0]["label"] == "Revenue"
    assert "2026-03-31" in groups[0]["metrics"][0]["value"]
    assert groups[0]["metrics"][0]["current_value"] == "26000000000"
    assert groups[0]["metrics"][0]["previous_value"] == "24000000000"
    assert groups[1]["statement"] == "Balance Sheet (quarterly)"


def test_build_panel_extracts_section_scoped_sec_xbrl_statement_groups():
    markdown = """## Official SEC XBRL detailed financial statements for MSFT

### Income statement
- Revenue = $331,839,000,000 (period end: 2026-06-30)
- Net income = $133,749,000,000 (period end: 2026-06-30)

### Balance sheet
- Total assets = $758,376,000,000 (period end: 2026-06-30)

### Request metadata
- Attempt = 1
"""

    panel = build_panel(
        "Financials",
        markdown,
        kind="financials",
        status="ok",
        sources=[],
    )

    groups = panel["meta"]["statement_groups"]
    assert [group["statement"] for group in groups] == [
        "Income statement",
        "Balance sheet",
    ]
    assert groups[0]["metrics"][0]["label"] == "Revenue"
    assert groups[1]["metrics"][0]["label"] == "Total assets"
    assert all(group["statement"] != "Request metadata" for group in groups)
