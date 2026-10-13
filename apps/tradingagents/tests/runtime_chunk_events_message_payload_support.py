from __future__ import annotations

from .runtime_chunk_events_message_class_support import DummyMessage


def build_runtime_chunk_event_payload():
    return {
        "messages": [
            DummyMessage(
                id="msg-1",
                content="hello world",
                tool_calls=[{"name": "fetch_quote", "args": {"ticker": "NVDA"}}],
            )
        ]
    }
