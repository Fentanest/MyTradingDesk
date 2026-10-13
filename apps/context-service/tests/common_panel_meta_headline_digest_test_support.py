from __future__ import annotations

from service.providers.common import build_panel


def build_headlines_panel_with_linkless_digest_entry():
    long_excerpt = " ".join(["요약"] * 120)
    return build_panel(
        "헤드라인",
        "\n".join(
            [
                "## 링크 없는 기사",
                "- Source: Bloomberg",
                "- Link status: unavailable from upstream feed",
                f"- Body excerpt: {long_excerpt}",
            ]
        ),
        kind="headlines",
    )
