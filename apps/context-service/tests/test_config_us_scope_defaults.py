from config_us_scope_defaults_test_support import load_us_bundle_and_panel_profiles


def test_us_bundle_profile_is_shallower_than_direct_panel_profile():
    bundle_profile, direct_profile = load_us_bundle_and_panel_profiles()

    assert bundle_profile.company_news_limit < direct_profile.company_news_limit
    assert bundle_profile.global_news_limit < direct_profile.global_news_limit
    assert bundle_profile.stocktwits_limit < direct_profile.stocktwits_limit
    assert bundle_profile.reddit_limit_per_sub < direct_profile.reddit_limit_per_sub
    assert (
        bundle_profile.financial_statement_max_lines_per_section
        < direct_profile.financial_statement_max_lines_per_section
    )
    assert bundle_profile.official_filing_max_headings < direct_profile.official_filing_max_headings
    assert bundle_profile.official_note_max_sections < direct_profile.official_note_max_sections
    assert bundle_profile.broker_report_limit < direct_profile.broker_report_limit
    assert bundle_profile.fundamentals_max_fields < direct_profile.fundamentals_max_fields
    assert (
        bundle_profile.market_microstructure_options_expiries_limit
        < direct_profile.market_microstructure_options_expiries_limit
    )
