from __future__ import annotations

from .memory_log_completed_entry_support import _resolve_entry
from .memory_log_storage_support import DECISION_BUY, make_log


class TestMemoryLogRotationDisabledDefault:
    def test_rotation_disabled_by_default(self, tmp_path):
        log = make_log(tmp_path)
        for index in range(7):
            _resolve_entry(log, "NVDA", f"2026-01-{index + 1:02d}", DECISION_BUY, f"Lesson {index}.")
        assert len(log.load_entries()) == 7
