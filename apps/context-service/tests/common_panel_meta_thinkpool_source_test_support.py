from __future__ import annotations

from service.providers.common import build_panel


def build_broker_reports_panel_with_thinkpool_summary():
    return build_panel(
        "증권사 리포트",
        "\n".join(
            [
                "## Recent ThinkPool headlines",
                "[05/22] '삼성전자' 52주 신고가 경신, 구조적 성장에 초점 - NH투자증권, BUY",
            ]
        ),
        kind="broker_reports",
    )
