from __future__ import annotations


class DummyMessage:
    def __init__(self, *, id: str, content: str, tool_calls):
        self.id = id
        self.content = content
        self.tool_calls = tool_calls
