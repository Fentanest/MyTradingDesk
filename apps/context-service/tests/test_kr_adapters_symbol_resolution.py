from __future__ import annotations

from kr_symbol_resolution_test_support import render_resolved_korean_ticker_symbol


def test_resolve_korean_ticker_symbol_uses_local_krx_listing_lookup(monkeypatch):
    resolved = render_resolved_korean_ticker_symbol(monkeypatch)

    assert resolved == "005930.KS"
