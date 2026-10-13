from __future__ import annotations

from tradingagents.doc_sync_markdown import DOC_SYNC_MATRIX_PATH, render_doc_sync_matrix


def test_doc_sync_matrix_doc_matches_renderer():
    assert DOC_SYNC_MATRIX_PATH.read_text(encoding="utf-8") == render_doc_sync_matrix()
