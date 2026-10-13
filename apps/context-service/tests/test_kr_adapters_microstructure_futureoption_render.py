from __future__ import annotations

from kr_microstructure_futureoption_test_support import render_domestic_futureoption_summary


def test_get_domestic_futureoption_market_summary_renders_official_board_snapshot(monkeypatch):
    rendered, _ = render_domestic_futureoption_summary(monkeypatch)

    assert "Official KIS domestic futures summary" in rendered
    assert "Source: open-trading-api -> KIS FHMIF10000000" in rendered
    assert "Name / price: 코스피200 선물 202606 / 366.15" in rendered
    assert "L1: bid 366.10 x 12 | ask 366.15 x 14" in rendered
    assert "Current OI / change: 281100 / 340" in rendered
