from __future__ import annotations


class FakePropagator:
    def __init__(self):
        self.initial_state_calls = []
        self.graph_args_calls = []

    def create_initial_state(self, *args, **kwargs):
        self.initial_state_calls.append((args, kwargs))
        return {"seed": "state"}

    def get_graph_args(self, callbacks):
        self.graph_args_calls.append(callbacks)
        return {}
