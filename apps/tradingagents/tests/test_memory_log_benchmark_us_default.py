"""TradingAgentsGraph US-default benchmark regression tests for memory logs."""

from unittest.mock import MagicMock

from tradingagents.graph.trading_graph import TradingAgentsGraph
from tradingagents.agents.utils.memory import TradingMemoryLog


def test_resolve_benchmark_us_ticker_defaults_to_spy():
    """US tickers (no dotted suffix) take the empty-suffix entry."""
    mock_graph = MagicMock(spec=TradingAgentsGraph)
    mock_graph.config = {
        "benchmark_ticker": None,
        "benchmark_map": {"": "SPY", ".T": "^N225"},
    }

    assert TradingAgentsGraph._resolve_benchmark(mock_graph, "NVDA") == "SPY"
    assert TradingAgentsGraph._resolve_benchmark(mock_graph, "AAPL") == "SPY"


def test_resolve_benchmark_bare_korean_code_is_unconfirmed_not_spy():
    mock_graph = MagicMock(spec=TradingAgentsGraph)
    mock_graph.config = {"benchmark_ticker": None, "benchmark_map": {"": "SPY", ".KS": "^KS11"}}

    assert TradingAgentsGraph._resolve_benchmark(mock_graph, "247540") is None
    assert TradingAgentsGraph._resolve_benchmark(mock_graph, "247540.KS") == "^KS11"


def test_unconfirmed_benchmark_still_records_watch_bot_fill_result(tmp_path):
    mock_graph = MagicMock(spec=TradingAgentsGraph)
    mock_graph.memory_log = TradingMemoryLog({"memory_log_path": str(tmp_path / "memory.md")})
    mock_graph.memory_log.store_decision("247540", "2026-07-01", "Rating: Buy", research_run_id="r1")
    mock_graph.config = {}
    mock_graph._resolve_benchmark.return_value = None
    mock_graph._fetch_watch_bot_outcome.return_value = {
        "raw_return_pct": 2.0, "holding_seconds": 86400, "realized_pnl": 10,
        "currency": "KRW", "source": "fill",
    }

    TradingAgentsGraph._resolve_pending_entries(mock_graph, "247540")

    restored = TradingMemoryLog({"memory_log_path": str(tmp_path / "memory.md")})
    [entry] = restored.load_entries()
    assert entry["ticker"] == "247540" and entry["run_id"] == "r1"
    assert entry["pending"] is False
    assert entry["raw"] == "+2.0%"
    assert entry["alpha"] == "n/a"
    assert entry["holding"] == "1d"
    assert "realized P&L +10 KRW, return +2.0%, source fill" in entry["reflection"]
    mock_graph._fetch_returns.assert_not_called()


def test_resolve_benchmark_brazil_and_regional_indexes():
    """Global exchanges map to their regional benchmark instead of SPY."""
    from tradingagents.default_config import DEFAULT_CONFIG

    mock_graph = MagicMock(spec=TradingAgentsGraph)
    mock_graph.config = {"benchmark_ticker": None,
                         "benchmark_map": DEFAULT_CONFIG["benchmark_map"]}
    expected = {
        "PETR4.SA": "^BVSP",
        "2330.TW": "^TWII",
        "6488.TWO": "^TWII",
        "005930.KS": "^KS11",
        "247540.KQ": "^KQ11",
        "D05.SI": "^STI",
        "SAP.DE": "^GDAXI",
        "MC.PA": "^FCHI",
        "ASML.AS": "^AEX",
        "NESN.SW": "^SSMI",
        "ENI.MI": "FTSEMIB.MI",
    }
    for ticker, index in expected.items():
        assert TradingAgentsGraph._resolve_benchmark(mock_graph, ticker) == index
