from __future__ import annotations

from contextlib import nullcontext
from unittest.mock import MagicMock, patch

from tradingagents.dataflows.config import get_config
from tradingagents.default_config import DEFAULT_CONFIG
from tradingagents.graph.trading_graph import TradingAgentsGraph


def test_propagate_exposes_resolved_market_profile_in_run_config(monkeypatch) -> None:
    graph = TradingAgentsGraph.__new__(TradingAgentsGraph)
    graph.config = {**DEFAULT_CONFIG, "market_profile": "auto"}
    graph._configured_market_profile = "auto"

    observed: dict[str, str] = {}

    def fake_run_graph(
        company_name,
        trade_date,
        *,
        asset_type="stock",
        market_profile=None,
        checkpoint_thread_id=None,
        portfolio=None,
    ):
        observed["run_config_profile"] = get_config()["market_profile"]
        observed["arg_profile"] = str(market_profile)
        return {"ok": True}, "HOLD"

    monkeypatch.setattr(graph, "checkpoint_scope", lambda *_a, **_kw: nullcontext(None))
    monkeypatch.setattr(graph, "_run_graph", fake_run_graph)

    state, decision = graph.propagate("005930.KS", "2026-04-10")
    assert state == {"ok": True}
    assert decision == "HOLD"
    assert observed == {"run_config_profile": "kr", "arg_profile": "kr"}


def test_fetch_returns_infers_kr_market_for_bare_six_digit_ticker() -> None:
    mock_graph = MagicMock(spec=TradingAgentsGraph)
    seen_markets: list[str] = []

    def fake_today(market: str) -> str:
        seen_markets.append(market)
        return "2026-04-20"

    with patch("tradingagents.graph.trading_graph.market_today_iso", side_effect=fake_today):
        result = TradingAgentsGraph._fetch_returns(mock_graph, "005930", "2026-04-19")

    assert result == (None, None, None, None)
    assert seen_markets == ["kr"]
