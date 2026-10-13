from __future__ import annotations

from pathlib import Path

from tradingagents.doc_sync_markdown import (
    render_doc_sync_by_document,
    write_doc_sync_by_document,
)


def test_write_doc_sync_by_document_round_trips_to_target_path(tmp_path: Path):
    destination = tmp_path / "doc-sync-by-document.md"

    written_path = write_doc_sync_by_document(destination)

    assert written_path == destination
    assert destination.read_text(encoding="utf-8") == render_doc_sync_by_document()
