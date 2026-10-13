from config_panel_scope_aliases_test_support import load_market_and_reports_profiles


def test_non_bundle_scopes_share_panel_profiles():
    (
        kr_reports_profile,
        kr_market_profile,
        us_reports_profile,
        us_market_profile,
    ) = load_market_and_reports_profiles()

    assert kr_market_profile == kr_reports_profile
    assert us_market_profile == us_reports_profile
