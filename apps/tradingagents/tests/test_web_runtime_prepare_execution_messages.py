from __future__ import annotations

from tradingagents.default_config import DEFAULT_CONFIG
from tradingagents.web.runtime_setup import prepare_runtime_execution

from .runtime_prepare_execution_graph_support import (
    FakeGraph,
    FakeStatsHandler,
    FakeTracker,
)
from .runtime_prepare_execution_state_support import (
    make_runtime_prepare_request,
    make_runtime_prepare_run,
)


def test_runtime_setup_prepare_execution_appends_runtime_summary_messages():
    run = make_runtime_prepare_run()
    messages: list[tuple[str, str]] = []

    prepare_runtime_execution(
        run,
        make_runtime_prepare_request(),
        default_config=DEFAULT_CONFIG,
        append_message_fn=lambda _run, kind, content: messages.append((kind, content)),
        update_agent_status_fn=lambda *_args: None,
        stats_handler_cls=FakeStatsHandler,
        build_analyst_execution_plan_fn=lambda analysts: {
            "analysts": list(analysts),
        },
        analyst_wall_time_tracker_cls=FakeTracker,
        trading_graph_cls=FakeGraph,
        get_initial_analyst_node_fn=lambda plan: plan["analysts"][0],
        analyst_agent_names={"market": "시장 분석가", "news": "뉴스 분석가"},
    )

    assert messages == [
        ("시스템", "선택한 티커: 005930.KS"),
        ("시스템", "감지된 자산 유형: stock"),
        ("시스템", "분석 날짜: 2026-05-30"),
        ("시스템", "선택한 분석가: 시장 분석가, 뉴스 분석가"),
    ]
