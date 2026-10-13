from __future__ import annotations


class FakeMemoryLog:
    def __init__(self):
        self.store_calls = []

    def get_past_context(self, ticker):
        return f"past:{ticker}"

    def store_decision(self, **kwargs):
        self.store_calls.append(kwargs)
