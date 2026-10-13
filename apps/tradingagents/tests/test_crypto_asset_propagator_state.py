from __future__ import annotations

from cli.models import AssetType
from tradingagents.graph.propagation import Propagator


def test_propagator_includes_asset_type_in_initial_state() -> None:
    state = Propagator().create_initial_state(
        "BTC-USD", "2026-04-18", asset_type=AssetType.CRYPTO.value
    )

    assert state["asset_type"] == AssetType.CRYPTO.value
