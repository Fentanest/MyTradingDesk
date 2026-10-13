from __future__ import annotations


def noop_node(*args, **kwargs):
    def _runner(state=None):
        return state

    return _runner
