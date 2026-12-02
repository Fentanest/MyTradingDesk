from __future__ import annotations

from us_market_microstructure_overview_test_support import render_us_market_microstructure_overview


def test_get_market_microstructure_overview_uses_local_us_components(monkeypatch):
    rendered = render_us_market_microstructure_overview(monkeypatch)

    assert rendered == (
        "## Orderbook\n\n## Options\n\n## In-house ETF direction proxy\n"
        "- derivatives context\n\n## Flow\n\n## Short"
    )


def test_us_overview_returns_completed_sections_within_total_budget(monkeypatch):
    from threading import Event

    from service.providers.adapters import us_microstructure

    release = Event()
    finished = Event()

    def slow(*args):
        release.wait(timeout=2)
        finished.set()
        return "## Late order book"

    monkeypatch.setattr(us_microstructure, "get_realtime_quote_orderbook", slow)
    monkeypatch.setattr(us_microstructure, "get_options_chain_analysis", lambda *a, **kw: "## Options")
    monkeypatch.setattr(us_microstructure, "get_us_derivatives_context_summary", lambda *a: "## Futures")
    monkeypatch.setattr(us_microstructure, "get_institutional_broker_flow", lambda *a: "## Flow")
    monkeypatch.setattr(us_microstructure, "get_short_interest_data", lambda *a: "## Short")
    try:
        result = us_microstructure.get_market_microstructure_overview("TEST", timeout_seconds=0.05)
        assert not finished.is_set()
        assert result.split("\n\n") == [
            "<orderbook unavailable: TimeBudgetExceeded>", "## Options", "## Futures", "## Flow", "## Short",
        ]
    finally:
        release.set()
