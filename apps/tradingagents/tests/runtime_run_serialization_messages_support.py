from __future__ import annotations


def build_runtime_run_serialization_messages():
    return [
        {
            "timestamp": f"12:00:{index:02d}",
            "type": "로그",
            "content": f"message-{index}",
        }
        for index in range(10)
    ]
