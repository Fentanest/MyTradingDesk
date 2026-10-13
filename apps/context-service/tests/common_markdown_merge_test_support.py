from __future__ import annotations

from service.providers.common import merge_markdown_blocks


def build_merged_markdown_without_placeholders() -> str:
    return merge_markdown_blocks(
        "<source unavailable: timeout>",
        "### Real section\n- item",
        "",
        "No usable rows returned",
    )
