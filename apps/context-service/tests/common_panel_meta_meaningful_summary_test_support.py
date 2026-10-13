from __future__ import annotations

from service.providers.common import build_panel


def build_broker_reports_panel_with_meaningful_summary():
    return build_panel(
        "증권사 리포트",
        "### Snapshot\nOfficial OpenDART Company Overview for 005930.KS\n180\nMarket context: 코스피 / 전기전자\nLink: https://example.com/report",
        kind="broker_reports",
    )
