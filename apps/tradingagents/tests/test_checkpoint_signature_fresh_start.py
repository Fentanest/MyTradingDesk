"""A different run signature must start fresh instead of resuming.

Dropping analysts changes the graph shape, so the old checkpoint is not a
valid resume point — and it must survive untouched for the original shape.
"""

import pytest

from tradingagents.graph.checkpointer import get_checkpointer, has_checkpoint, thread_id

from .checkpoint_resume_test_support import DEFAULT_DATE, DEFAULT_TICKER, build_graph

SIGNATURE_FULL = "analysts=market,news,fundamentals|asset=stock"
SIGNATURE_TRIMMED = "analysts=market|asset=stock"  # dropped analysts -> new shape


@pytest.mark.unit
def test_different_signature_starts_fresh(tmp_path):
    crash_flag = {"enabled": False}
    builder = build_graph(crash_flag)
    ticker = DEFAULT_TICKER
    date = DEFAULT_DATE

    crash_flag["enabled"] = True
    thread_full = thread_id(ticker, date, SIGNATURE_FULL)
    with get_checkpointer(str(tmp_path), ticker) as saver:
        graph = builder.compile(checkpointer=saver)
        try:
            graph.invoke({"count": 0}, config={"configurable": {"thread_id": thread_full}})
        except RuntimeError as exc:
            assert str(exc) == "simulated mid-analysis crash"
        else:
            raise AssertionError("expected simulated mid-analysis crash")

    assert has_checkpoint(str(tmp_path), ticker, date, SIGNATURE_FULL)
    # A different graph shape has no checkpoint to resume from.
    assert not has_checkpoint(str(tmp_path), ticker, date, SIGNATURE_TRIMMED)

    crash_flag["enabled"] = False
    thread_trimmed = thread_id(ticker, date, SIGNATURE_TRIMMED)
    assert thread_full != thread_trimmed
    with get_checkpointer(str(tmp_path), ticker) as saver:
        graph = builder.compile(checkpointer=saver)
        result = graph.invoke(
            {"count": 0}, config={"configurable": {"thread_id": thread_trimmed}}
        )

    assert result["count"] == 11
    # The full-signature checkpoint remains untouched.
    assert has_checkpoint(str(tmp_path), ticker, date, SIGNATURE_FULL)
