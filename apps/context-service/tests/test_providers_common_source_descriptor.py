from __future__ import annotations

from common_source_descriptor_test_support import (
    build_empty_source_descriptor_from_placeholder,
)


def test_build_source_descriptor_hides_placeholder_preview():
    descriptor = build_empty_source_descriptor_from_placeholder()

    assert descriptor["status"] == "empty"
    assert descriptor["preview"] == ""
