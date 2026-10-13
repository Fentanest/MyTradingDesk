from __future__ import annotations

from service.providers.common import build_panel


def build_broker_reports_panel_with_broker_action_summary():
    return build_panel(
        "증권사 리포트",
        "\n".join(
            [
                "## Recent broker actions",
                "None: Tigress Financial | action=main | Strong Buy -> Strong Buy",
            ]
        ),
        kind="broker_reports",
    )
