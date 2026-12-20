"""Settlement entry/exit timing, benchmark alignment, final closes, and reporting."""

from __future__ import annotations

import threading
import time
from types import SimpleNamespace

import pandas as pd
import pytest

import tradingagents.graph.trading_graph as tg
from tradingagents.agents.utils.memory import TradingMemoryLog
from tradingagents.graph.trading_graph import Settlement, TradingAgentsGraph

from .memory_log_storage_support import DECISION_BUY, make_log


def _closes(by_symbol):
    """A candle-store stand-in serving each symbol's frame between the dates asked."""
    def read(symbol, start_date, end_date):
        frame = by_symbol[symbol]
        if frame.empty:
            return frame
        tz = getattr(frame.index, "tz", None)
        start = pd.Timestamp(start_date, tz=tz)
        end = pd.Timestamp(end_date, tz=tz)
        return frame[(frame.index >= start) & (frame.index <= end)]
    return read


def _frame(prices, index):
    return pd.DataFrame({"Close": prices}, index=index)


def _settle_graph(log, reflector, returns):
    graph = object.__new__(TradingAgentsGraph)
    graph.memory_log = log
    graph.reflector = reflector
    graph.config = {"holding_period_days": 5}
    graph._resolve_benchmark = lambda ticker: "SPY"
    graph._fetch_returns = returns
    return graph


@pytest.mark.unit
def test_a_decision_is_scored_from_the_first_close_after_its_date(monkeypatch):
    stock = _frame([100.0, 150.0, 150.0, 150.0, 150.0, 150.0, 165.0],
                   pd.bdate_range("2026-01-05", periods=7))
    spy = _frame([400.0] * 7, pd.bdate_range("2026-01-05", periods=7))
    monkeypatch.setattr(tg, "market_today_iso", lambda market: "2026-02-02")
    monkeypatch.setattr(tg, "load_candle_store_ohlcv", _closes({"NVDA": stock, "SPY": spy}))

    raw, alpha, days, resolved = TradingAgentsGraph._fetch_returns(None, "NVDA", "2026-01-05")

    assert raw == pytest.approx(0.10) and alpha == pytest.approx(0.10)
    assert resolved == "2026-01-13"


@pytest.mark.unit
def test_a_seven_day_market_is_scored_against_the_benchmark_over_the_same_dates(monkeypatch):
    coin = _frame([100.0 + i for i in range(10)], pd.date_range("2026-01-03", periods=10, freq="D"))
    weekdays = pd.bdate_range("2025-12-29", "2026-01-16")
    spy = _frame([400.0 + 2 * i for i in range(len(weekdays))], weekdays)
    monkeypatch.setattr(tg, "market_today_iso", lambda market: "2026-02-02")
    monkeypatch.setattr(tg, "load_candle_store_ohlcv", _closes({"BTC-USD": coin, "SPY": spy}))

    raw, alpha, days, resolved = TradingAgentsGraph._fetch_returns(
        None, "BTC-USD", "2026-01-03", 5, "SPY"
    )

    assert resolved == "2026-01-09"
    assert raw == pytest.approx(106.0 / 101.0 - 1)
    assert alpha == pytest.approx(raw - (spy["Close"]["2026-01-09"] / spy["Close"]["2026-01-02"] - 1))


@pytest.mark.unit
def test_bars_stamped_in_different_time_zones_meet_on_their_dates(monkeypatch):
    coin = _frame([100.0 + i for i in range(10)],
                  pd.date_range("2026-01-03", periods=10, freq="D", tz="UTC"))
    weekdays = pd.bdate_range("2025-12-29", "2026-01-16", tz="America/New_York")
    spy = _frame([400.0 + 2 * i for i in range(len(weekdays))], weekdays)
    monkeypatch.setattr(tg, "market_today_iso", lambda market: "2026-02-02")
    monkeypatch.setattr(tg, "load_candle_store_ohlcv", _closes({"BTC-USD": coin, "SPY": spy}))

    raw, alpha, _, resolved = TradingAgentsGraph._fetch_returns(None, "BTC-USD", "2026-01-03", 5, "SPY")

    assert resolved == "2026-01-09"
    spy_by_day = spy["Close"].tz_localize(None)
    assert alpha == pytest.approx(raw - (spy_by_day["2026-01-09"] / spy_by_day["2026-01-02"] - 1))


@pytest.mark.unit
def test_the_outcome_waits_for_the_benchmark_to_trade_through_the_window(monkeypatch):
    coin = _frame([100.0 + i for i in range(10)], pd.date_range("2026-01-03", periods=10, freq="D"))
    spy = _frame([400.0, 401.0, 402.0], pd.to_datetime(["2026-01-02", "2026-01-05", "2026-01-06"]))
    monkeypatch.setattr(tg, "market_today_iso", lambda market: "2026-02-02")
    monkeypatch.setattr(tg, "load_candle_store_ohlcv", _closes({"BTC-USD": coin, "SPY": spy}))

    assert TradingAgentsGraph._fetch_returns(None, "BTC-USD", "2026-01-03", 5, "SPY") == (None, None, None, None)


@pytest.mark.unit
def test_a_missing_or_non_price_close_is_skipped_not_scored(monkeypatch):
    idx = pd.bdate_range("2026-01-05", periods=8)
    stock = _frame([100.0, float("nan"), 101.0, 102.0, 103.0, 104.0, 105.0, 106.0], idx)
    spy = _frame([400.0 + i for i in range(8)], idx)
    monkeypatch.setattr(tg, "market_today_iso", lambda market: "2026-02-02")
    monkeypatch.setattr(tg, "load_candle_store_ohlcv", _closes({"NVDA": stock, "SPY": spy}))

    raw, alpha, _, resolved = TradingAgentsGraph._fetch_returns(None, "NVDA", "2026-01-05", 5, "SPY")
    assert raw == pytest.approx(106.0 / 101.0 - 1)
    assert resolved == "2026-01-14"

    zero = _frame([0.0, 100.0, 101.0, 102.0, 103.0, 104.0, 105.0, 106.0], idx)
    monkeypatch.setattr(tg, "load_candle_store_ohlcv", _closes({"NVDA": zero, "SPY": spy}))
    raw, _, _, _ = TradingAgentsGraph._fetch_returns(None, "NVDA", "2026-01-02", 5, "SPY")
    assert raw == pytest.approx(105.0 / 100.0 - 1)


@pytest.mark.unit
def test_a_bar_of_a_session_still_trading_is_not_scored(monkeypatch):
    days = pd.bdate_range("2026-01-02", "2026-01-13", tz="Asia/Shanghai")
    stock = _frame([100.0 + i for i in range(len(days))], days)
    index = _frame([3000.0] * len(days), days)
    monkeypatch.setattr(tg, "load_candle_store_ohlcv", _closes({"600519.SS": stock, "000001.SS": index}))
    monkeypatch.setattr(tg, "market_today_iso", lambda market: "2026-01-13")
    assert TradingAgentsGraph._fetch_returns(None, "600519.SS", "2026-01-05", 5, "000001.SS") == (None, None, None, None)

    monkeypatch.setattr(tg, "market_today_iso", lambda market: "2026-01-14")
    assert TradingAgentsGraph._fetch_returns(None, "600519.SS", "2026-01-05", 5, "000001.SS")[3] == "2026-01-13"


@pytest.mark.unit
def test_a_decision_before_a_long_market_closure_settles(monkeypatch):
    days = pd.bdate_range("2026-09-21", "2026-10-30")
    days = days[(days < "2026-10-01") | (days > "2026-10-07")]
    stock = _frame([100.0 + i for i in range(len(days))], days)
    index = _frame([3000.0 + i for i in range(len(days))], days)
    monkeypatch.setattr(tg, "load_candle_store_ohlcv", _closes({"600519.SS": stock, "000001.SS": index}))
    monkeypatch.setattr(tg, "market_today_iso", lambda market: "2026-11-02")

    _, _, days_held, resolved = TradingAgentsGraph._fetch_returns(None, "600519.SS", "2026-09-29", 5, "000001.SS")
    assert resolved == "2026-10-14" and days_held == 5


@pytest.mark.unit
def test_a_benchmark_shut_past_the_window_is_fetched_again(monkeypatch):
    days = pd.bdate_range("2026-09-14", "2026-10-30")
    stock = _frame([100.0 + i for i in range(len(days))], days)
    shut = days[(days < "2026-09-30") | (days > "2026-10-20")]
    index = _frame([3000.0 + i for i in range(len(shut))], shut)
    monkeypatch.setattr(tg, "load_candle_store_ohlcv", _closes({"AAPL": stock, "000001.SS": index}))
    monkeypatch.setattr(tg, "market_today_iso", lambda market: "2026-11-02")

    assert TradingAgentsGraph._fetch_returns(None, "AAPL", "2026-09-29", 5, "000001.SS")[3] == "2026-10-07"


@pytest.mark.unit
def test_a_series_with_no_usable_close_stays_pending(monkeypatch):
    days = pd.bdate_range("2026-01-02", "2026-01-30", tz="America/New_York")
    empty = _frame([float("nan")] * len(days), days)
    index = _frame([400.0 + i for i in range(len(days))], days)
    monkeypatch.setattr(tg, "load_candle_store_ohlcv", _closes({"NVDA": empty, "SPY": index}))
    monkeypatch.setattr(tg, "market_today_iso", lambda market: "2026-02-02")
    assert TradingAgentsGraph._fetch_returns(None, "NVDA", "2026-01-05", 5, "SPY") == (None, None, None, None)


@pytest.mark.unit
def test_a_window_that_cannot_have_traded_asks_for_no_prices(monkeypatch):
    monkeypatch.setattr(tg, "market_today_iso", lambda market: "2026-01-08")
    monkeypatch.setattr(tg, "load_candle_store_ohlcv", lambda *a, **k: pytest.fail("fetched prices"))
    assert TradingAgentsGraph._fetch_returns(None, "NVDA", "2026-01-05", 5, "SPY") == (None, None, None, None)


class _Reflector:
    def __init__(self, result="Held up.", slow=0.0, interrupt_on=None):
        self.calls = []
        self.result = result
        self.slow = slow
        self.interrupt_on = interrupt_on

    def reflect_on_final_decision(self, **kwargs):
        self.calls.append(kwargs)
        if self.interrupt_on is not None and len(self.calls) == self.interrupt_on:
            raise KeyboardInterrupt
        if self.slow:
            time.sleep(self.slow)
        if isinstance(self.result, Exception):
            raise self.result
        return self.result


@pytest.mark.unit
def test_two_runs_settling_at_once_reflect_once(tmp_path, monkeypatch):
    log = make_log(tmp_path)
    log.store_decision("AAPL", "2026-01-05", DECISION_BUY)
    reflector = _Reflector(slow=0.2)
    results = []
    graphs = [_settle_graph(log, reflector, lambda *a, **k: (0.05, 0.02, 5, "2026-01-12"))
              for _ in range(2)]

    threads = [threading.Thread(target=lambda g=g: results.append(g._resolve_pending_entries("AAPL")))
               for g in graphs]
    [t.start() for t in threads]
    [t.join() for t in threads]

    assert len(reflector.calls) == 1
    assert sorted(len(r.settled) for r in results) == [0, 1]


@pytest.mark.unit
def test_an_interrupted_pass_keeps_the_outcomes_it_finished(tmp_path):
    log = make_log(tmp_path)
    log.store_decision("AAPL", "2026-01-05", DECISION_BUY)
    log.store_decision("AAPL", "2026-01-12", DECISION_BUY)
    graph = _settle_graph(log, _Reflector(interrupt_on=2),
                          lambda *a, **k: (0.05, 0.02, 5, "2026-01-20"))

    with pytest.raises(KeyboardInterrupt):
        graph._resolve_pending_entries("AAPL")

    assert [e["date"] for e in log.get_pending_entries()] == ["2026-01-12"]


@pytest.mark.unit
def test_a_price_failure_and_reflection_failure_are_reported(tmp_path):
    log = make_log(tmp_path)
    log.store_decision("AAPL", "2026-01-05", DECISION_BUY)
    log.store_decision("AAPL", "2026-01-12", DECISION_BUY)

    def broken(*a, **k):
        raise RuntimeError("vendor outage")

    graph = _settle_graph(log, _Reflector(), broken)
    result = graph._resolve_pending_entries("AAPL")
    assert result.settled == []
    assert len(result.failed) == 2 and "prices unavailable" in result.failed[0][2]

    graph = _settle_graph(log, _Reflector(result=RuntimeError("provider down")),
                          lambda *a, **k: (0.05, 0.02, 5, "2026-01-20"))
    result = graph._resolve_pending_entries("AAPL")
    assert result.settled == [] and "reflection failed" in result.failed[0][2]
    assert len(log.get_pending_entries()) == 2


@pytest.mark.unit
def test_settle_pending_and_settle_all_pending_return_settled_decisions(tmp_path, monkeypatch):
    log = make_log(tmp_path)
    log.store_decision("AAPL", "2026-01-05", DECISION_BUY)
    log.store_decision("MSFT", "2026-01-05", DECISION_BUY)

    graph = object.__new__(TradingAgentsGraph)
    graph.memory_log = log
    graph.reflector = _Reflector()
    graph.config = {"holding_period_days": 5}
    graph._resolve_benchmark = lambda ticker: "SPY"
    graph._fetch_returns = lambda *a, **k: (0.05, 0.02, 5, "2026-01-12")

    result = graph.settle_pending("AAPL")
    assert result.settled == [("AAPL", "2026-01-05")]
    result = graph.settle_all_pending()
    assert result.settled == [("MSFT", "2026-01-05")]
    assert not log.get_pending_entries()


@pytest.mark.unit
def test_the_graph_settles_every_ticker_under_its_own_config(tmp_path):
    from tradingagents.dataflows.config import get_config

    graph = object.__new__(TradingAgentsGraph)
    graph.config = {"holding_period_days": 5, "output_language": "Deutsch"}
    graph.memory_log = make_log(tmp_path)
    graph.memory_log.store_decision("AAPL", "2026-01-05", DECISION_BUY)
    seen = []
    graph._resolve_pending_entries = lambda ticker, wait=True: (
        seen.append(get_config()["output_language"]) or Settlement(settled=[("AAPL", "2026-01-05")])
    )

    assert graph.settle_all_pending().settled == [("AAPL", "2026-01-05")]
    assert seen == ["Deutsch"]
