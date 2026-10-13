from __future__ import annotations

from .deepseek_structured_output_test_support import SampleSchema, bound_kwargs, client


def test_schema_is_still_bound_as_tool():
    bound = client("deepseek-reasoner").with_structured_output(SampleSchema)
    kwargs = bound_kwargs(bound)
    tools = kwargs.get("tools", [])
    assert any(
        tool.get("function", {}).get("name") == "SampleSchema" for tool in tools
    ), f"schema not bound as a tool: {tools}"
