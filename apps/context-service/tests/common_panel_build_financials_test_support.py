from __future__ import annotations

from service.providers.common import build_panel


def build_financials_panel_from_csv_fallback():
    return build_panel(
        "재무제표",
        (
            "# Income Statement (quarterly) for NVDA\n"
            "# Data retrieved on: 2026-05-23 09:00:00\n"
            "\n"
            ",2026-03-31,2025-12-31\n"
            "Revenue,26000000000,24000000000\n"
            "Net Income,15000000000,12000000000\n"
            "\n"
            "# Balance Sheet (quarterly) for NVDA\n"
            "# Data retrieved on: 2026-05-23 09:00:00\n"
            "\n"
            ",2026-03-31,2025-12-31\n"
            "Cash And Cash Equivalents,9000000000,7000000000\n"
        ),
        kind="financials",
        status="ok",
    )
