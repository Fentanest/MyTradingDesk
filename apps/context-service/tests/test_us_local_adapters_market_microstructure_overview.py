from __future__ import annotations

from us_market_microstructure_overview_test_support import render_us_market_microstructure_overview


def test_get_market_microstructure_overview_uses_local_us_components(monkeypatch):
    rendered = render_us_market_microstructure_overview(monkeypatch)

    assert rendered == (
        "## Orderbook\n\n## Options\n\n## In-house ETF direction proxy\n"
        "- derivatives context\n\n## Flow\n\n## Short"
    )
