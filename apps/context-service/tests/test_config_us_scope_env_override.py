from config_us_scope_env_override_test_support import (
    load_us_panel_profile_with_env_override,
)


def test_us_panel_profile_allows_env_override(monkeypatch):
    profile = load_us_panel_profile_with_env_override(monkeypatch)

    assert profile.market_microstructure_options_expiries_limit == 4
    assert profile.company_news_limit == 11
