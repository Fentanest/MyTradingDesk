from __future__ import annotations

from .runtime_graph_run_memory_log_support import FakeMemoryLog
from .runtime_graph_run_workflow_support import FakePropagator, FakeWorkflow


class FakeGraph:
    def __init__(self):
        self.workflow = FakeWorkflow()
        self.graph = self.workflow
        self.propagator = FakePropagator()
        self.memory_log = FakeMemoryLog()
        self.market_profile = None
        self.ticker = None
        self.curr_state = None
        self.pending_entries = None
        self.logged = None

    def resolve_instrument_context(self, ticker, asset_type="stock", market_profile=None):
        # 실제 TradingAgentsGraph 와 동일한 계약: 실행 시작 시 1회 해석해
        # state["instrument_context"] 로 실린다(업스트림 #814). 테스트에서는
        # yfinance 조회 없이 결정적인 문자열을 돌려준다.
        return f"instrument:{ticker}:{asset_type}:{market_profile}"

    def _resolve_pending_entries(self, ticker):
        self.pending_entries = ticker

    def _log_state(self, analysis_date, final_state):
        self.logged = (analysis_date, final_state)
