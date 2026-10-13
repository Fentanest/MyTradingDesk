from __future__ import annotations

from .deepseek_structured_output_test_support import SampleSchema, bound_kwargs, client


def test_chat_sends_tool_choice():
    bound = client("deepseek-chat").with_structured_output(SampleSchema)
    assert bound_kwargs(bound).get("tool_choice") is not None
