from tradingagents.graph.checkpointer import (
    checkpoint_step,
    get_checkpointer,
    has_checkpoint,
    thread_id,
)

from .checkpoint_resume_test_support import DEFAULT_DATE, DEFAULT_TICKER, build_graph


def test_checkpoint_crash_and_resume(tmp_path):
    crash_flag = {"enabled": False}
    builder = build_graph(crash_flag)
    ticker = DEFAULT_TICKER
    date = DEFAULT_DATE
    cfg = {"configurable": {"thread_id": thread_id(ticker, date)}}

    crash_flag["enabled"] = True
    with get_checkpointer(str(tmp_path), ticker) as saver:
        graph = builder.compile(checkpointer=saver)
        try:
            graph.invoke({"count": 0}, config=cfg)
        except RuntimeError as exc:
            assert str(exc) == "simulated mid-analysis crash"
        else:
            raise AssertionError("expected simulated mid-analysis crash")

    assert has_checkpoint(str(tmp_path), ticker, date)
    assert checkpoint_step(str(tmp_path), ticker, date) == 1

    crash_flag["enabled"] = False
    with get_checkpointer(str(tmp_path), ticker) as saver:
        graph = builder.compile(checkpointer=saver)
        result = graph.invoke(None, config=cfg)

    assert result["count"] == 11
