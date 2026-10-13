"""번들이 없으면 `execute_runtime_graph` 는 그래프를 한 번도 stream 하지 않는다.

종전에는 경고 메시지 한 줄만 남기고 전 그래프를 끝까지 돌렸다. 이 포크의
애널리스트는 live tool 을 하나도 안 쓰므로(`GraphSetup.setup_graph()` 이
`uses_tools=True` 를 거부) 번들이 비면 회복 경로가 없고, 남는 건 토큰 소모뿐이다.
그래서 여기서 지키는 것은 메시지 문구가 아니라 **stream 호출 횟수 0** 이다.
"""

from __future__ import annotations

import threading

import pytest

from tradingagents.web.runtime_graph_run import (
    ContextBundleUnavailableError,
    execute_runtime_graph,
)

BUNDLE = {"status": "ok", "analyst_blocks": {"market": "m"}}


class _Run:
    def __init__(self):
        self.lock = threading.RLock()
        self.cancel_requested = False
        self.messages = []
        self.stats = {}
        self.checkpoint_note = None


class _Graph:
    """stream 이 몇 번 불렸는지만 센다."""

    def __init__(self):
        self.stream_calls = 0
        self.curr_state = None
        self.graph = self
        self.workflow = self
        self.propagator = self
        self.memory_log = self

    # graph.graph.stream
    def stream(self, _state, **_kwargs):
        self.stream_calls += 1
        return iter([{"final_trade_decision": "BUY"}])

    # propagator
    def create_initial_state(self, *_a, **_kw):
        return {}

    def get_graph_args(self, **_kw):
        return {}

    # memory_log
    def get_past_context(self, _ticker):
        return ""

    def store_decision(self, **_kw):
        return None

    # graph helpers
    def resolve_instrument_context(self, *_a, **_kw):
        return ""

    def _log_state(self, *_a, **_kw):
        return None

    def compile(self, **_kw):
        return self


def _call(fetch_result, *, allow_empty=None, monkeypatch=None):
    run = _Run()
    graph = _Graph()
    if monkeypatch is not None:
        if allow_empty is None:
            monkeypatch.delenv("TRADINGAGENTS_ALLOW_EMPTY_BUNDLE", raising=False)
        else:
            monkeypatch.setenv("TRADINGAGENTS_ALLOW_EMPTY_BUNDLE", allow_empty)

    result = execute_runtime_graph(
        graph,
        run,
        {
            "ticker": "000660.KS",
            "analysis_date": "2026-07-28",
            "asset_type": "stock",
        },
        {"checkpoint_enabled": False, "data_cache_dir": "/tmp"},
        resolved_market_profile="kr",
        stats_handler=type("S", (), {"get_stats": lambda self: {}})(),
        wall_time_tracker=None,
        fetch_context_bundle_fn=lambda **_kw: fetch_result,
        summarize_context_bundle_fn=lambda b: {
            "received": bool(b),
            "status": "ok" if b else "missing",
            "summary": "요약",
            "warning": None if b else "미수신",
            "source_status": {},
        },
        apply_context_bundle_meta_fn=lambda _run, _meta: None,
        build_context_bundle_messages_fn=lambda _b, _m: [],
        append_message_fn=lambda r, t, c: r.messages.append((t, c)),
        process_chunk_fn=lambda *_a, **_kw: None,
        get_checkpointer_fn=lambda *_a: None,
        checkpoint_step_fn=lambda *_a: None,
        clear_checkpoint_fn=lambda *_a: None,
        thread_id_fn=lambda *_a: "tid",
    )
    return run, graph, result


def test_missing_bundle_aborts_before_any_llm_work(monkeypatch):
    run = graph = None
    with pytest.raises(ContextBundleUnavailableError):
        run, graph, _ = _call(None, monkeypatch=monkeypatch)

    # 예외가 났으므로 위 바인딩은 못 쓴다 — 별도로 다시 확인한다.
    probe = _Graph()

    def boom(**_kw):
        return None

    with pytest.raises(ContextBundleUnavailableError):
        execute_runtime_graph(
            probe,
            _Run(),
            {"ticker": "000660.KS", "analysis_date": "2026-07-28", "asset_type": "stock"},
            {"checkpoint_enabled": False, "data_cache_dir": "/tmp"},
            resolved_market_profile="kr",
            stats_handler=type("S", (), {"get_stats": lambda self: {}})(),
            wall_time_tracker=None,
            fetch_context_bundle_fn=boom,
            summarize_context_bundle_fn=lambda b: {
                "received": False,
                "status": "missing",
                "summary": "미수신",
                "warning": "미수신",
                "source_status": {},
            },
            apply_context_bundle_meta_fn=lambda _r, _m: None,
            build_context_bundle_messages_fn=lambda _b, _m: [],
            append_message_fn=lambda r, t, c: r.messages.append((t, c)),
            process_chunk_fn=lambda *_a, **_kw: None,
            get_checkpointer_fn=lambda *_a: None,
            checkpoint_step_fn=lambda *_a: None,
            clear_checkpoint_fn=lambda *_a: None,
            thread_id_fn=lambda *_a: "tid",
        )

    assert probe.stream_calls == 0


def test_a_present_bundle_still_runs_the_graph(monkeypatch):
    monkeypatch.delenv("TRADINGAGENTS_ALLOW_EMPTY_BUNDLE", raising=False)
    _run, graph, (final_state, bundle) = _call(BUNDLE, monkeypatch=monkeypatch)

    assert graph.stream_calls == 1
    assert bundle == BUNDLE
    assert final_state["final_trade_decision"] == "BUY"


def test_the_escape_hatch_lets_an_empty_run_proceed(monkeypatch):
    _run, graph, (_final, bundle) = _call(None, allow_empty="1", monkeypatch=monkeypatch)

    assert graph.stream_calls == 1
    assert bundle is None


def test_the_error_reason_reaches_the_user(monkeypatch):
    monkeypatch.delenv("TRADINGAGENTS_ALLOW_EMPTY_BUNDLE", raising=False)
    run = _Run()

    with pytest.raises(ContextBundleUnavailableError):
        execute_runtime_graph(
            _Graph(),
            run,
            {"ticker": "000660.KS", "analysis_date": "2026-07-28", "asset_type": "stock"},
            {"checkpoint_enabled": False, "data_cache_dir": "/tmp"},
            resolved_market_profile="kr",
            stats_handler=type("S", (), {"get_stats": lambda self: {}})(),
            wall_time_tracker=None,
            # 사유를 함께 주는 페처 형태
            fetch_context_bundle_fn=lambda **_kw: (None, "45초 안에 안 끝났습니다"),
            summarize_context_bundle_fn=lambda b: {
                "received": False,
                "status": "missing",
                "summary": "미수신",
                "warning": "일반 경고",
                "source_status": {},
            },
            apply_context_bundle_meta_fn=lambda _r, _m: None,
            build_context_bundle_messages_fn=lambda _b, _m: [],
            append_message_fn=lambda r, t, c: r.messages.append((t, c)),
            process_chunk_fn=lambda *_a, **_kw: None,
            get_checkpointer_fn=lambda *_a: None,
            checkpoint_step_fn=lambda *_a: None,
            clear_checkpoint_fn=lambda *_a: None,
            thread_id_fn=lambda *_a: "tid",
        )

    joined = " ".join(c for _t, c in run.messages)
    # 일반 경고가 아니라 구체적 사유가 사용자에게 보여야 한다.
    assert "45초 안에 안 끝났습니다" in joined
    assert "TRADINGAGENTS_ALLOW_EMPTY_BUNDLE" in joined
