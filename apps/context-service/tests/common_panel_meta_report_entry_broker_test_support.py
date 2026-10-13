from __future__ import annotations

from service.providers.common import build_panel


def build_broker_reports_panel_with_iso_broker_summary():
    return build_panel(
        "브로커 리포트",
        "\n".join(
            [
                "### Recent broker actions",
                "- 2026-05-14 21:39:01: Tigress Financial | action=main | Strong Buy -> Strong Buy",
            ]
        ),
        kind="broker_reports",
    )
