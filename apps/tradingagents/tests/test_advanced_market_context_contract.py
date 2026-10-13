from __future__ import annotations

from tradingagents.dataflows import advanced_market_data


def test_orderbook_tool_reuses_context_service_market_scope(monkeypatch):
    captured = {}

    def fake_bundle(**kwargs):
        captured.update(kwargs)
        return {
            "analyst_blocks": {
                "market": {
                    "orderbook_summary": (
                        "## US order-book snapshot for NVDA\n\n"
                        "- Source: open-trading-api -> LS GSC/GSH realtime store\n"
                        "- Current price / currency: 190 / USD\n\n"
                        "## Options chain analysis for NVDA\n\n- Call OI / Put OI: 1 / 2"
                    )
                }
            }
        }

    monkeypatch.setattr(advanced_market_data, "fetch_context_bundle", fake_bundle)

    rendered = advanced_market_data.get_realtime_quote_orderbook("NVDA", "2026-08-26")

    assert captured == {
        "ticker": "NVDA",
        "market_profile": "us",
        "analysis_date": "2026-08-26",
        "scope": "market",
    }
    assert "LS GSC/GSH realtime store" in rendered
    assert "Options chain analysis" not in rendered


def test_orderbook_tool_does_not_fallback_when_context_is_unavailable(monkeypatch):
    monkeypatch.setattr(advanced_market_data, "fetch_context_bundle", lambda **kwargs: None)
    monkeypatch.setattr(
        advanced_market_data,
        "_yf_ticker",
        lambda ticker: (_ for _ in ()).throw(AssertionError("must not use yfinance quote fallback")),
    )

    rendered = advanced_market_data.get_realtime_quote_orderbook("005930.KS", "2026-08-26")

    assert "context-service market bundle failed" in rendered
