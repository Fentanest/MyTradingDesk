from __future__ import annotations

from service.providers import us as us_provider


def test_build_us_bundle_market_scope_never_loads_sec_statement_history(monkeypatch):
    monkeypatch.setattr(
        us_provider,
        "get_market_microstructure_overview",
        lambda *args, **kwargs: "### Market microstructure\n- LS",
    )
    monkeypatch.setattr(
        us_provider,
        "get_technical_indicators",
        lambda *args, **kwargs: "### Technical indicators\n- store",
    )
    monkeypatch.setattr(
        us_provider,
        "build_statement_history_groups",
        lambda *args, **kwargs: (_ for _ in ()).throw(
            AssertionError("market scope must not access SEC statement history")
        ),
    )

    bundle = us_provider.build_us_bundle("NVDA", "2026-08-26", scope="market")

    assert bundle["scope"] == "market"
    assert bundle["analyst_blocks"]["market"]["technical_indicators_block"]
    assert bundle["panels"]["financials"]["meta"]["statement_history_groups"] == []
