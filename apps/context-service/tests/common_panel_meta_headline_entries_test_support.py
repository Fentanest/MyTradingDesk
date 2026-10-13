from __future__ import annotations

from service.providers.common import build_panel


def build_headlines_panel_with_structured_entries():
    return build_panel(
        "헤드라인",
        "\n".join(
            [
                "## 첫 번째 기사",
                "- Source: 한경비즈니스",
                "- Published: 2026.05.23 09:04",
                "- Link: https://example.com/article-1",
                "- Body excerpt: 기사 요약 1",
                "",
                "## 두 번째 기사",
                "- Source: 매경이코노미",
                "- Published: 2026.05.23 09:01",
                "본문 문단 2",
            ]
        ),
        kind="headlines",
    )
