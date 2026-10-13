from __future__ import annotations

from app_context_source_alias_fetch_test_support import fetch_source_alias_payload


def test_source_alias_endpoint_reads_panel_scope(monkeypatch):
    _, captured = fetch_source_alias_payload(monkeypatch)

    assert captured == [("kr", "005930", "2026-05-23", False, "headlines")]
