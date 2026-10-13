from __future__ import annotations


class FakeGraph:
    def __init__(self, analysts, *, config, debug, callbacks):
        self.analysts = analysts
        self.config = config
        self.debug = debug
        self.callbacks = callbacks
