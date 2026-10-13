from __future__ import annotations

from service.providers.common import build_panel


def build_broker_reports_panel_with_dotted_date_summary():
    return build_panel(
        "증권사 리포트",
        "\n".join(
            [
                "### 반도체 업황 회복",
                "- 26.05.21 미래에셋증권 리포트 요약",
            ]
        ),
        kind="broker_reports",
    )
