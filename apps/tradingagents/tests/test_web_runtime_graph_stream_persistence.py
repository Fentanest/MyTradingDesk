from __future__ import annotations

from .runtime_graph_execution_execute_support import execute_graph_run_with_context_bundle


def test_runtime_graph_run_persists_streamed_state_and_checkpoint_cleanup():
    result = execute_graph_run_with_context_bundle()

    run = result["run"]
    graph = result["graph"]
    processed_chunks = result["processed_chunks"]
    final_state = result["final_state"]
    cleared = result["cleared"]
    checkpoint_ctx = result["checkpoint_ctx"]
    messages = result["messages"]

    assert graph.workflow.last_kwargs["config"]["configurable"]["thread_id"] == "thread:NVDA:2026-05-26"
    assert graph.propagator.initial_state_calls == [
        (
            ("NVDA", "2026-05-26"),
            {
                "asset_type": "stock",
                "market_profile": "us",
                "past_context": "past:NVDA",
                "instrument_context": "instrument:NVDA:stock:us",
                "context_bundle": result["fetched_context_bundle"],
            },
        )
    ]
    assert processed_chunks == [{"market_report": "market body"}, {"final_trade_decision": "BUY"}]
    assert final_state == {"market_report": "market body", "final_trade_decision": "BUY"}
    assert graph.curr_state == final_state
    assert graph.logged == ("2026-05-26", final_state)
    assert graph.memory_log.store_calls == [
        {
            "ticker": "NVDA",
            "trade_date": "2026-05-26",
            "final_trade_decision": "BUY",
            "research_run_id": "run-1",
        }
    ]
    assert cleared == [("/tmp/cache", "NVDA", "2026-05-26")]
    assert checkpoint_ctx.exited is True
    assert graph.workflow.compile_calls == ["saver", None]
    assert run.stats == {"llm_calls": 2}
    assert messages[1][0] == "수집"  # 체크포인트 메시지 다음, 첫 외부 수집 전에 노출
    stale_index = next(i for i, item in enumerate(messages) if "기업·시장 뉴스 부분 수집" in item[1])
    analysis_index = next(i for i, item in enumerate(messages) if item[1] == "수집한 정보를 분석 중입니다.")
    assert stale_index < analysis_index
