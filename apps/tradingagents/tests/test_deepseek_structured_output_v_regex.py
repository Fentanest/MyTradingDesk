from __future__ import annotations

from .deepseek_structured_output_test_support import SampleSchema, bound_kwargs, client


def test_future_v_variant_via_regex():
    bound = client("deepseek-v5-hypothetical").with_structured_output(SampleSchema)
    kwargs = bound_kwargs(bound)
    assert kwargs.get("tool_choice") is None or "tool_choice" not in kwargs
