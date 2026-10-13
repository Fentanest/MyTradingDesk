from __future__ import annotations


def build_runtime_run_serialization_tool_calls():
    return [
        {"timestamp": f"12:01:{index:02d}", "name": f"tool-{index}", "args": "{}"}
        for index in range(10)
    ]
