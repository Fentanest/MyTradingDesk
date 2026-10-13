from __future__ import annotations


class FakeWorkflow:
    def __init__(self):
        self.compile_calls = []
        self.last_init_state = None
        self.last_kwargs = None

    def compile(self, checkpointer=None):
        self.compile_calls.append(checkpointer)
        return self

    def stream(self, init_state, **kwargs):
        self.last_init_state = init_state
        self.last_kwargs = kwargs
        yield {"market_report": "market body"}
        yield {"final_trade_decision": "BUY"}
