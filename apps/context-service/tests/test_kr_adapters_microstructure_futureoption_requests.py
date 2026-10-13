from __future__ import annotations

from kr_microstructure_futureoption_test_support import render_domestic_futureoption_summary


def test_get_domestic_futureoption_market_summary_requests_ls_summary(monkeypatch):
    _, requested_urls = render_domestic_futureoption_summary(monkeypatch)

    assert requested_urls == ["http://api-gateway:2997/api/domestic-fo/quote/ls-summary"]
