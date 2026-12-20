"""The config of the run in progress is scoped with a ContextVar (#1369)."""

from __future__ import annotations

import copy
import threading

import pytest

import tradingagents.default_config as default_config
from tradingagents.dataflows.config import get_config, run_config, set_config
from tradingagents.dataflows.interface import get_vendor


@pytest.mark.unit
def test_a_run_reads_its_own_graphs_vendors_not_the_last_graph_built():
    first = copy.deepcopy(default_config.DEFAULT_CONFIG)
    first["tool_vendors"] = {"get_balance_sheet": "alpha_vantage,yfinance"}
    set_config(first)
    second = copy.deepcopy(default_config.DEFAULT_CONFIG)

    with run_config(second):
        assert get_vendor("fundamental_data", "get_balance_sheet") == "yfinance"


@pytest.mark.unit
def test_concurrent_runs_each_read_their_own_config():
    barrier = threading.Barrier(2)
    results = {}

    def run(name, vendor):
        config = copy.deepcopy(default_config.DEFAULT_CONFIG)
        config["tool_vendors"] = {"get_balance_sheet": vendor}
        with run_config(config):
            barrier.wait(timeout=5)
            results[name] = get_vendor("fundamental_data", "get_balance_sheet")

    threads = [threading.Thread(target=run, args=("a", "alpha_vantage")),
               threading.Thread(target=run, args=("b", "yfinance,alpha_vantage"))]
    [t.start() for t in threads]
    [t.join() for t in threads]

    assert results == {"a": "alpha_vantage", "b": "yfinance,alpha_vantage"}


@pytest.mark.unit
def test_a_run_config_missing_a_newer_key_still_reads_the_default():
    config = copy.deepcopy(default_config.DEFAULT_CONFIG)
    del config["news_article_limit"]
    with run_config(config):
        assert get_config()["news_article_limit"] == default_config.DEFAULT_CONFIG["news_article_limit"]


@pytest.mark.unit
def test_propagate_and_settle_pending_scope_the_graph_config():
    import tradingagents.graph.trading_graph as tg

    graph = object.__new__(tg.TradingAgentsGraph)
    graph.config = {"output_language": "Deutsch", "tool_vendors": {"get_stock_data": "x"}}
    graph.selected_analysts = ("market",)
    graph._configured_market_profile = "us"
    seen_propagate, seen_settle = [], []

    class _Check:
        def __enter__(self):
            return None

        def __exit__(self, *a):
            return False

    graph.checkpoint_scope = lambda *a, **k: _Check()
    graph._run_graph = lambda *a, **k: seen_propagate.append(get_config()["output_language"]) or ({}, "Hold")
    graph._resolve_pending_entries = lambda ticker, wait=True: seen_settle.append(
        get_config()["output_language"]
    ) or tg.Settlement()

    graph.propagate("AAPL", "2026-01-05")
    graph.settle_pending("AAPL")

    assert seen_propagate == ["Deutsch"] and seen_settle == ["Deutsch"]
