from __future__ import annotations

from service.providers.common import build_panel


def build_official_filings_panel_with_numbered_subheading():
    return build_panel(
        "공시 / 원문",
        "### 주식등의대량보유상황보고서(일반) (company: 삼성전자)\nLink: https://dart.example\n4. 매출 및 수주상황",
        kind="official_filings",
    )
