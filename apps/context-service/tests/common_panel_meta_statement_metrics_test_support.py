from __future__ import annotations

from service.providers.common import build_panel


def build_financials_panel_with_statement_metrics():
    return build_panel(
        "재무제표",
        "\n".join(
            [
                "## Income statement",
                "- Income statement: Revenue = 10조원",
                "- Income statement: Operating profit = 2조원",
                "## Balance sheet",
                "- Balance sheet: Assets = 50조원",
            ]
        ),
        kind="financials",
    )
