from __future__ import annotations

from service.providers.common import build_panel


def build_broker_reports_panel_with_recommendation_row():
    return build_panel(
        "증권사 리포트",
        "\n".join(
            [
                "## Recommendation rows",
                "2026-05-20 00:00:00: firm=Tigress Financial | to=Buy | from=Hold | action=up",
            ]
        ),
        kind="broker_reports",
    )
