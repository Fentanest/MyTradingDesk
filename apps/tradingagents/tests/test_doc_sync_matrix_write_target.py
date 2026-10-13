from __future__ import annotations

from pathlib import Path

from tradingagents.doc_sync_markdown import render_doc_sync_matrix, write_doc_sync_matrix


def test_write_doc_sync_matrix_round_trips_to_target_path(tmp_path: Path):
    destination = tmp_path / "doc-sync-matrix.md"

    written_path = write_doc_sync_matrix(destination)

    assert written_path == destination
    assert destination.read_text(encoding="utf-8") == render_doc_sync_matrix()
