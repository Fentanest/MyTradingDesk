"""TradingMemoryLog empty-file load regression."""

from .memory_log_storage_support import make_log


def test_load_entries_empty_file(tmp_path):
    log = make_log(tmp_path)
    assert log.load_entries() == []
