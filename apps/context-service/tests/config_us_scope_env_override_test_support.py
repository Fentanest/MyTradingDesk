from __future__ import annotations

from service.config import get_us_context_scope_profile


def load_us_panel_profile_with_env_override(monkeypatch):
    monkeypatch.setenv(
        "CONTEXT_SERVICE_US_PANEL_MARKET_MICROSTRUCTURE_OPTIONS_EXPIRIES_LIMIT", "4"
    )
    monkeypatch.setenv("CONTEXT_SERVICE_US_PANEL_COMPANY_NEWS_LIMIT", "11")
    return get_us_context_scope_profile("reports")
