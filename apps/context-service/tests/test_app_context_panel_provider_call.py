from __future__ import annotations

from app_context_panel_fetch_test_support import fetch_panel_payload


def test_panel_endpoint_reads_bundle(monkeypatch):
    _, captured = fetch_panel_payload(monkeypatch)

    assert captured == [("us", "NVDA", "2026-05-23", False, "official")]
