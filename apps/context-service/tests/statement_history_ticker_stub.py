from __future__ import annotations

from statement_history_frame_fixture_support import build_dummy_statement_history_frames


class DummyTicker:
    def __init__(self):
        for name, frame in build_dummy_statement_history_frames().items():
            setattr(self, name, frame)
