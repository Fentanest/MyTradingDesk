from __future__ import annotations

import time

from service.providers.adapters import kr_microstructure


def test_market_microstructure_returns_at_its_internal_budget(monkeypatch):
    def slow_orderbook(*_args, **_kwargs):
        time.sleep(0.15)
        return "## Orderbook\n- late"

    monkeypatch.setattr(kr_microstructure, "get_realtime_quote_orderbook", slow_orderbook)
    monkeypatch.setattr(
        kr_microstructure,
        "get_options_chain_analysis",
        lambda *_args, **_kwargs: "## Options\n- ready",
    )
    monkeypatch.setattr(
        kr_microstructure,
        "get_domestic_futureoption_market_summary",
        lambda *_args, **_kwargs: "## Futures\n- ready",
    )
    monkeypatch.setattr(
        kr_microstructure,
        "get_derivatives_daily_snapshot_krx",
        lambda *_args, **_kwargs: "## Derivatives\n- ready",
    )
    monkeypatch.setattr(
        kr_microstructure,
        "get_institutional_broker_flow",
        lambda *_args, **_kwargs: "## Flow\n- ready",
    )
    monkeypatch.setattr(
        kr_microstructure,
        "get_short_interest_data",
        lambda *_args, **_kwargs: "## Short\n- ready",
    )

    started = time.monotonic()
    rendered = kr_microstructure.get_market_microstructure_overview(
        "005930.KS",
        "2026-05-23",
        timeout_seconds=0.02,
    )
    elapsed = time.monotonic() - started

    assert elapsed < 0.10
    assert rendered.startswith("<orderbook unavailable: TimeBudgetExceeded>")
    assert "## Options\n- ready" in rendered
    assert rendered.index("## Options") < rendered.index("## Futures")
