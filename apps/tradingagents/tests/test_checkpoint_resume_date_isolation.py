from tradingagents.graph.checkpointer import (
    get_checkpointer,
    has_checkpoint,
    thread_id,
)

from .checkpoint_resume_test_support import DEFAULT_DATE, DEFAULT_TICKER, build_graph


def test_different_date_starts_fresh(tmp_path):
    crash_flag = {"enabled": False}
    builder = build_graph(crash_flag)
    ticker = DEFAULT_TICKER
    date1 = DEFAULT_DATE
    date2 = "2026-04-21"

    crash_flag["enabled"] = True
    thread1 = thread_id(ticker, date1)
    with get_checkpointer(str(tmp_path), ticker) as saver:
        graph = builder.compile(checkpointer=saver)
        try:
            graph.invoke({"count": 0}, config={"configurable": {"thread_id": thread1}})
        except RuntimeError as exc:
            assert str(exc) == "simulated mid-analysis crash"
        else:
            raise AssertionError("expected simulated mid-analysis crash")

    assert has_checkpoint(str(tmp_path), ticker, date1)
    assert not has_checkpoint(str(tmp_path), ticker, date2)

    crash_flag["enabled"] = False
    thread2 = thread_id(ticker, date2)
    assert thread1 != thread2

    with get_checkpointer(str(tmp_path), ticker) as saver:
        graph = builder.compile(checkpointer=saver)
        result = graph.invoke({"count": 0}, config={"configurable": {"thread_id": thread2}})

    assert result["count"] == 11
    assert has_checkpoint(str(tmp_path), ticker, date1)
