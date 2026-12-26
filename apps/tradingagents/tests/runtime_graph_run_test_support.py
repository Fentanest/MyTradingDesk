"""Shared minimal run/graph doubles for ``execute_runtime_graph`` tests."""

from __future__ import annotations

import threading


class _Run:
    def __init__(self):
        self.lock = threading.RLock()
        self.cancel_requested = False
        self.messages = []
        self.stats = {}
        self.checkpoint_note = None
