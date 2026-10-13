from __future__ import annotations

from tradingagents.graph.analyst_execution import ANALYST_NODE_SPECS


def test_default_analyst_specs_are_bundle_only() -> None:
    for key in ("market", "social", "news", "fundamentals"):
        assert ANALYST_NODE_SPECS[key].uses_tools is False
