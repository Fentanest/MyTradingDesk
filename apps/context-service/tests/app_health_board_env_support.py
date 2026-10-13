from __future__ import annotations


def install_health_board_profile_env(monkeypatch) -> None:
    monkeypatch.setenv("CONTEXT_SERVICE_US_PANEL_COMPANY_NEWS_LIMIT", "11")
    monkeypatch.setenv("CONTEXT_SERVICE_KR_BUNDLE_POLICY_INCLUDE_ECOS", "true")
