from __future__ import annotations

from app_context_build_history_load_support import load_bundle_with_recent_build_history


def test_load_or_build_bundle_records_recent_build_source_summary(monkeypatch):
    captured: list[dict] = []

    load_bundle_with_recent_build_history(monkeypatch, captured)

    assert captured[0]["source_count"] == 3
    assert captured[0]["slow_sources"][0]["source"] == "financial_statements"
