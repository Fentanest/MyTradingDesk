from __future__ import annotations

from kr_disclosures_placeholder_test_support import render_disclosures_placeholder


def test_get_recent_disclosures_dart_without_api_key_returns_placeholder(monkeypatch):
    rendered = render_disclosures_placeholder(monkeypatch)

    assert "OPENDART_API_KEY not set" in rendered
