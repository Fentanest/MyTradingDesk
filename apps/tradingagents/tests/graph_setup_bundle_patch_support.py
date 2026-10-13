from __future__ import annotations

import tradingagents.graph.setup as graph_setup_module

from .graph_setup_noop_node_support import noop_node


def patch_bundle_only_graph_builders(
    monkeypatch, *, include_sentiment: bool = False
) -> None:
    monkeypatch.setattr(graph_setup_module, "create_market_analyst", lambda llm: noop_node())
    if include_sentiment:
        monkeypatch.setattr(
            graph_setup_module, "create_sentiment_analyst", lambda llm: noop_node()
        )
    monkeypatch.setattr(graph_setup_module, "create_news_analyst", lambda llm: noop_node())
    monkeypatch.setattr(
        graph_setup_module, "create_fundamentals_analyst", lambda llm: noop_node()
    )
    monkeypatch.setattr(graph_setup_module, "create_msg_delete", lambda: noop_node())
    monkeypatch.setattr(graph_setup_module, "create_bull_researcher", lambda llm: noop_node())
    monkeypatch.setattr(graph_setup_module, "create_bear_researcher", lambda llm: noop_node())
    monkeypatch.setattr(graph_setup_module, "create_research_manager", lambda llm: noop_node())
    monkeypatch.setattr(graph_setup_module, "create_trader", lambda llm: noop_node())
    monkeypatch.setattr(
        graph_setup_module, "create_aggressive_debator", lambda llm: noop_node()
    )
    monkeypatch.setattr(graph_setup_module, "create_neutral_debator", lambda llm: noop_node())
    monkeypatch.setattr(
        graph_setup_module, "create_conservative_debator", lambda llm: noop_node()
    )
    monkeypatch.setattr(
        graph_setup_module, "create_portfolio_manager", lambda llm: noop_node()
    )
