from __future__ import annotations

from kr_short_interest_render_support import render_short_interest_data


def test_get_short_interest_data_uses_selected_stock_kis_short_and_loan_rows(monkeypatch):
    rendered = render_short_interest_data(monkeypatch)

    assert "Official KIS short-selling / securities-lending summary for 005930.KS" in rendered
    assert "volume=12345, value=250000000, ratio=4.51%" in rendered
    assert "new=1000, repaid=400, balance=50000, change=600, value=123000000" in rendered
    assert "Market-wide short-sale ranking is intentionally unsupported" in rendered
