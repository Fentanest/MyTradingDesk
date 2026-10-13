from __future__ import annotations

from service.providers.common import build_panel


def build_broker_reports_panel_with_report_entry_aliases():
    return build_panel(
        "증권사 리포트",
        "\n".join(
            [
                "### 반도체 업황 회복",
                "- Company: 삼성전자",
                "- Broker: 미래에셋증권",
                "- Published: 26.05.21",
                "- Views: 1,234",
                "- Link: https://example.com/report/1",
                "- Original-text excerpt: 메모 요약",
            ]
        ),
        kind="broker_reports",
    )
