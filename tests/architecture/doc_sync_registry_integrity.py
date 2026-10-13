from __future__ import annotations

from pathlib import Path
from tradingagents.doc_sync_registry import iter_doc_sync_entries

ROOT = Path(__file__).resolve().parents[2]


def test_doc_sync_registry_all_paths_exist():
    """All source_paths and doc_paths in doc_sync_registry must point to existing files."""
    entries = iter_doc_sync_entries()
    assert len(entries) > 0, "No entries found in doc_sync_registry"
    for entry in entries:
        # source_path check (relative to root)
        source_file = ROOT / entry.source_path
        assert source_file.is_file(), f"doc_sync_registry source file missing: {entry.source_path} (resolved: {source_file})"

        # doc_paths checks (relative to root)
        for doc_path in entry.doc_paths:
            doc_file = ROOT / doc_path
            assert doc_file.is_file(), f"doc_sync_registry doc file missing: {doc_path} (resolved: {doc_file})"
