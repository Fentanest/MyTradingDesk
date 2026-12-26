"""Shared helpers for ``TradingAgentsGraph._run_signature`` regression slices."""

from __future__ import annotations

from tradingagents.graph.trading_graph import TradingAgentsGraph


def bare_trading_graph(config=None, **attrs):
    """A TradingAgentsGraph carrying only what ``_run_signature`` reads.

    ``__init__`` builds LLM clients and the whole node graph; the signature
    helper is pure, so exercise it on a bare instance.  Callers may supply an
    alternate ``config`` (e.g. ``_get_provider_kwargs`` slices) or extra
    attributes.
    """
    graph = object.__new__(TradingAgentsGraph)
    graph.selected_analysts = ("market", "news")
    if config is None:
        config = {"max_debate_rounds": 1, "max_risk_discuss_rounds": 1}
    graph.config = config
    # market_profile 은 일부러 세팅하지 않는다. 실행 전 인스턴스에는 이 속성이
    # 없을 수 있고, _run_signature 의 getattr 폴백이 그 경로를 담당한다.
    for name, value in attrs.items():
        setattr(graph, name, value)
    return graph
