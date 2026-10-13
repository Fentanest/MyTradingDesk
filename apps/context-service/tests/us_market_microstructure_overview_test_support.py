from __future__ import annotations

from service.providers.adapters import us_microstructure


def render_us_market_microstructure_overview(monkeypatch) -> str:
    monkeypatch.setattr(us_microstructure, "get_realtime_quote_orderbook", lambda *args, **kwargs: "## Orderbook")
    monkeypatch.setattr(us_microstructure, "get_options_chain_analysis", lambda *args, **kwargs: "## Options")
    monkeypatch.setattr(
        us_microstructure,
        "get_us_derivatives_context_summary",
        lambda *args, **kwargs: "## In-house ETF direction proxy\n- derivatives context",
    )
    monkeypatch.setattr(us_microstructure, "get_institutional_broker_flow", lambda *args, **kwargs: "## Flow")
    monkeypatch.setattr(us_microstructure, "get_short_interest_data", lambda *args, **kwargs: "## Short")
    return us_microstructure.get_market_microstructure_overview("NVDA", "2026-05-23")
