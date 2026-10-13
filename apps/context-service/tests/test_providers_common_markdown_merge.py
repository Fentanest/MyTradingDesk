from __future__ import annotations

from common_markdown_merge_test_support import (
    build_merged_markdown_without_placeholders,
)


def test_merge_markdown_blocks_skips_placeholder_text():
    merged = build_merged_markdown_without_placeholders()

    assert merged == "### Real section\n- item"
