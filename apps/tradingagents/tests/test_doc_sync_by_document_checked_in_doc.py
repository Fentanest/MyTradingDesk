from __future__ import annotations

from tradingagents.doc_sync_markdown import (
    DOC_SYNC_BY_DOCUMENT_PATH,
    render_doc_sync_by_document,
)


def test_doc_sync_by_document_doc_matches_renderer():
    assert DOC_SYNC_BY_DOCUMENT_PATH.read_text(encoding="utf-8") == render_doc_sync_by_document()
