from __future__ import annotations

from pathlib import Path

from tradingagents.doc_sync_registry import iter_doc_sync_entries


REPO_ROOT = Path(__file__).resolve().parents[3]


def test_doc_sync_registry_points_to_existing_sources_and_docs():
    entries = iter_doc_sync_entries()

    assert entries
    assert len(entries) == len({entry.key for entry in entries})
    assert len(entries) == len({entry.source_path for entry in entries})

    for entry in entries:
        assert entry.category in {"prompt", "source"}
        assert (REPO_ROOT / entry.source_path).is_file(), entry.source_path
        assert entry.doc_paths
        for doc_path in entry.doc_paths:
            assert doc_path.startswith("docs/tradingagents/"), doc_path
            assert (REPO_ROOT / doc_path).is_file(), doc_path
