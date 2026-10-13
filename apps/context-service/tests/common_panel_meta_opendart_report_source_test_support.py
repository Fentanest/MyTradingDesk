from __future__ import annotations

from service.providers.common import build_panel


def build_broker_reports_panel_with_opendart_snapshot():
    return build_panel(
        "증권사 리포트",
        "\n".join(
            [
                "## OpenDART periodic-report body snapshot for 005930.KS",
                "- Report: 분기보고서 (2026.03)",
                "- Receipt date: 20260515",
                "- Receipt no: 20260515002181",
            ]
        ),
        kind="broker_reports",
    )
