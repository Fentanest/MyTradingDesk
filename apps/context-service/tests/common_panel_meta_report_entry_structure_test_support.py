from __future__ import annotations

from service.providers.common import build_panel


def build_broker_reports_panel_with_structured_report_entries():
    return build_panel(
        "증권사 리포트",
        "\n".join(
            [
                "## 리포트 A",
                "목표주가 상향 조정",
                "- 핵심 포인트 1",
                "- 핵심 포인트 2",
                "## 리포트 B",
                "실적 추정치 유지",
            ]
        ),
        kind="broker_reports",
    )
