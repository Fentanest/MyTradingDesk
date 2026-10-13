from __future__ import annotations

from service.providers.adapters import kr_microstructure


def render_market_microstructure_overview(monkeypatch) -> str:
    monkeypatch.setattr(
        kr_microstructure,
        "get_realtime_quote_orderbook",
        lambda *args, **kwargs: "## Full 10-level order-book snapshot\n- orderbook",
    )
    monkeypatch.setattr(
        kr_microstructure,
        "get_options_chain_analysis",
        lambda *args, **kwargs: "## Options chain analysis\n- options",
    )
    monkeypatch.setattr(
        kr_microstructure,
        "get_domestic_futureoption_market_summary",
        lambda *args, **kwargs: "## Official KIS domestic futureoption board summary\n- futures board",
    )
    monkeypatch.setattr(
        kr_microstructure,
        "get_derivatives_daily_snapshot_krx",
        lambda *args, **kwargs: "## KRX derivatives daily trading snapshot\n- derivatives",
    )
    monkeypatch.setattr(
        kr_microstructure,
        "get_institutional_broker_flow",
        lambda *args, **kwargs: "## Korean institutional / broker flow\n- flow",
    )
    monkeypatch.setattr(
        kr_microstructure,
        "get_short_interest_data",
        lambda *args, **kwargs: "## Korean short-selling data\n- short",
    )
    return kr_microstructure.get_market_microstructure_overview("005930.KS", "2026-05-23")
