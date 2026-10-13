from __future__ import annotations

from kr_microstructure_overview_test_support import render_market_microstructure_overview


def test_get_market_microstructure_overview_uses_local_components(monkeypatch):
    rendered = render_market_microstructure_overview(monkeypatch)

    assert "orderbook" in rendered
    assert "options" in rendered
    assert "futures board" in rendered
    assert "derivatives" in rendered
    assert "flow" in rendered
    assert "short" in rendered
