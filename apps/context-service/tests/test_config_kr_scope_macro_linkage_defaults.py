from config_kr_scope_defaults_test_support import load_kr_bundle_and_panel_profiles


def test_kr_macro_linkage_bundle_profile_trims_only_the_table_rows():
    bundle_profile, direct_profile = load_kr_bundle_and_panel_profiles()

    # 관측 구간과 롤링 창이 스코프마다 달라지면 같은 날짜의 상관·베타가 갈리므로 고정한다.
    assert bundle_profile.us_macro_linkage_look_back_days == 365
    assert direct_profile.us_macro_linkage_look_back_days == 365
    assert bundle_profile.us_macro_linkage_rolling_window == 60
    assert direct_profile.us_macro_linkage_rolling_window == 60

    assert bundle_profile.us_macro_linkage_max_rows == 12
    assert direct_profile.us_macro_linkage_max_rows == 20

    # bundle 스코프는 다른 소스도 전부 조여져 있다(policy 2.5s, insider 4.0s).
    # 링키지만 예산 밖에 두면 프롬프트 하나가 번들 빌드를 통째로 늘린다.
    assert bundle_profile.us_macro_linkage_timeout_seconds == 8.0
    assert direct_profile.us_macro_linkage_timeout_seconds == 15.0
