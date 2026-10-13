from __future__ import annotations

from service.providers.adapters import kr_official


def render_disclosures_placeholder(monkeypatch) -> str:
    monkeypatch.delenv("OPENDART_API_KEY", raising=False)
    return kr_official.get_recent_disclosures_dart("005930.KS", "2026-05-01", "2026-05-23")
