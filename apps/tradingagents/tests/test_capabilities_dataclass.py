"""Capability table dataclass immutability regression test."""

from dataclasses import FrozenInstanceError

import pytest

from tradingagents.llm_clients.capabilities import get_capabilities


@pytest.mark.unit
def test_capabilities_dataclass_is_frozen():
    """Capability rows are immutable so they can be safely shared."""
    caps = get_capabilities("deepseek-chat")
    with pytest.raises(FrozenInstanceError):
        caps.supports_tool_choice = False  # type: ignore[misc]
