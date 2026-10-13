from __future__ import annotations

from tradingagents.dataflows import krx_openapi


def reset_krx_resolution_state(monkeypatch) -> None:
    monkeypatch.setattr(krx_openapi, "_RESOLVED_TICKER_CACHE", {})
    monkeypatch.setattr(krx_openapi, "_candidate_dates", lambda curr_date=None: ["20260523"])
