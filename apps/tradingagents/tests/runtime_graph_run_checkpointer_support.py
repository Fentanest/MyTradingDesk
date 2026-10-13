from __future__ import annotations


class FakeCheckpointer:
    def __init__(self):
        self.exited = False

    def __enter__(self):
        return "saver"

    def __exit__(self, exc_type, exc, tb):
        self.exited = True
