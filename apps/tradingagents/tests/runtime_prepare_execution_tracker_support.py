from __future__ import annotations


class FakeTracker:
    def __init__(self, plan):
        self.plan = plan
        self.started: list[str] = []

    def mark_started(self, analyst: str) -> None:
        self.started.append(analyst)
