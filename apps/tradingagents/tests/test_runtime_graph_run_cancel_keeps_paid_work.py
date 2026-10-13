"""강제 중지는 **이미 과금된 노드의 결과를 버리지 않는다**.

강제 중지는 LangGraph 노드 경계에서만 걸린다. 사용자가 버튼을 누른 시점에
진행 중이던 LLM 호출은 끊지 못하고 끝까지 돌며, 그 호출은 이미 과금됐다.
종전 루프는 도착한 chunk 를 `process_chunk` 에 넘기기 **전에** 취소를 던져서,
방금 돈을 낸 노드의 보고서와 토큰 집계가 통째로 버려졌다 — 실측 런
b9bdbd20c265 은 뉴스 애널리스트 호출이 완료됐는데도 `llm_calls: 2` 로 남았다.

여기서 지키는 계약은 두 가지다: (1) 도착한 chunk 는 반영한다, (2) 그 다음
노드는 실행하지 않는다.
"""

from __future__ import annotations

import threading

import pytest

from tradingagents.web.runtime_graph_run import execute_runtime_graph
from tradingagents.web.runtime_model import RunCancelledError

BUNDLE = {"status": "ok", "analyst_blocks": {"news": "n"}}


class _Run:
    def __init__(self):
        self.lock = threading.RLock()
        self.cancel_requested = False
        self.messages = []
        self.stats = {}
        self.checkpoint_note = None


class _StatsHandler:
    """노드가 끝날 때마다 llm_calls 가 늘어나는 집계기."""

    def __init__(self):
        self.calls = 0

    def get_stats(self):
        return {"llm_calls": self.calls}


class _Graph:
    """두 번째 chunk 를 내놓기 전에 사용자가 취소를 누른 상황을 만든다."""

    def __init__(self, run, stats_handler):
        self._run = run
        self._stats = stats_handler
        self.yielded = 0
        self.curr_state = None
        self.graph = self
        self.workflow = self
        self.propagator = self
        self.memory_log = self

    def stream(self, _state, **_kwargs):
        def _gen():
            for index in range(3):
                # 노드가 LLM 호출을 마쳤다 = 과금됐다.
                self._stats.calls += 1
                self.yielded += 1
                if index == 0:
                    # 첫 노드가 도는 동안 사용자가 강제 중지를 눌렀다.
                    self._run.cancel_requested = True
                yield {f"node_{index}": {"report": f"paid report {index}"}}

        return _gen()

    def create_initial_state(self, *_a, **_kw):
        return {}

    def get_graph_args(self, **_kw):
        return {}

    def get_past_context(self, _ticker):
        return ""

    def store_decision(self, **_kw):
        return None

    def resolve_instrument_context(self, *_a, **_kw):
        return ""

    def _log_state(self, *_a, **_kw):
        return None

    def compile(self, **_kw):
        return self


def _run_until_cancelled():
    run = _Run()
    stats_handler = _StatsHandler()
    graph = _Graph(run, stats_handler)
    processed: list[dict] = []

    with pytest.raises(RunCancelledError):
        execute_runtime_graph(
            graph,
            run,
            {"ticker": "000660.KS", "analysis_date": "2026-07-29", "asset_type": "stock"},
            {"checkpoint_enabled": False, "data_cache_dir": "/tmp"},
            resolved_market_profile="kr",
            stats_handler=stats_handler,
            wall_time_tracker=None,
            fetch_context_bundle_fn=lambda **_kw: BUNDLE,
            summarize_context_bundle_fn=lambda b: {
                "received": True,
                "status": "ok",
                "summary": "ok",
                "warning": None,
                "source_status": {},
            },
            apply_context_bundle_meta_fn=lambda _run, _meta: None,
            build_context_bundle_messages_fn=lambda _b, _m: [],
            append_message_fn=lambda r, t, c: r.messages.append((t, c)),
            process_chunk_fn=lambda _run, chunk, _tracker: processed.append(chunk),
            get_checkpointer_fn=lambda *_a: None,
            checkpoint_step_fn=lambda *_a: None,
            clear_checkpoint_fn=lambda *_a: None,
            thread_id_fn=lambda *_a: "tid",
        )

    return run, graph, processed


def test_the_already_paid_chunk_is_kept():
    _run, _graph, processed = _run_until_cancelled()

    assert processed == [{"node_0": {"report": "paid report 0"}}]


def test_token_stats_of_the_paid_call_are_visible():
    run, _graph, _processed = _run_until_cancelled()

    # 과금된 호출 1건이 집계에 남아야 사용자가 청구분을 확인할 수 있다.
    assert run.stats == {"llm_calls": 1}


def test_no_further_node_runs_after_cancel():
    _run, graph, _processed = _run_until_cancelled()

    assert graph.yielded == 1
