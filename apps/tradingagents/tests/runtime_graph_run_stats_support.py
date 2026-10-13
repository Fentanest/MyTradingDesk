from __future__ import annotations


class FakeStatsHandler:
    def __init__(self):
        self.calls = 0

    def get_stats(self):
        self.calls += 1
        return {"llm_calls": self.calls}
