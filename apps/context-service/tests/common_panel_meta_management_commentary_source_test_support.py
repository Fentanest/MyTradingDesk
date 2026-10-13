from __future__ import annotations

from service.providers.common import build_panel


def build_broker_reports_panel_with_management_commentary_title():
    return build_panel(
        "증권사 리포트",
        "\n".join(
            [
                "## Earnings call / management commentary for 005930.KS",
                "- Status: fallback narrative is provided below.",
            ]
        ),
        kind="broker_reports",
    )
