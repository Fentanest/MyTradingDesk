from __future__ import annotations

from service.providers.common import build_panel


def build_official_filings_panel_with_basic_entry():
    return build_panel(
        "공시 / 원문",
        "\n".join(
            [
                "## 주요 공시",
                "Link: https://dart.example/filing",
                "매출 성장률이 개선되었습니다.",
                "- 영업이익 개선",
            ]
        ),
        kind="official_filings",
    )
