from __future__ import annotations


class FakeFrame:
    def __init__(self, rows):
        self._rows = rows

    @property
    def empty(self):
        return len(self._rows) == 0

    def head(self, n):
        return FakeFrame(self._rows[:n])

    def tail(self, n):
        return FakeFrame(self._rows[-n:])

    def reset_index(self):
        return self

    def iterrows(self):
        for idx, row in enumerate(self._rows):
            yield idx, row
