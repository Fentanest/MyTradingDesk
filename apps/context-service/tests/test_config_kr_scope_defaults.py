from config_kr_scope_defaults_test_support import load_kr_bundle_and_panel_profiles


def test_kr_bundle_profile_is_shallower_than_direct_panel_profile():
    bundle_profile, direct_profile = load_kr_bundle_and_panel_profiles()

    assert bundle_profile.domestic_news_body_limit == 0
    assert direct_profile.domestic_news_body_limit > bundle_profile.domestic_news_body_limit
    # Toss 공개 API 는 실측 0.17초라 번들에서도 수집한다. 예전엔 defer 로 감성
    # 애널리스트가 소스 하나를 통째로 잃고 있었다. 비싼 건 수집이 아니라
    # 토픽 라벨용 yfinance `.info` 조회(0.4~1.2초)이므로 그쪽만 번들에서 끈다.
    assert bundle_profile.toss_defer_comment_feed is False
    assert direct_profile.toss_defer_comment_feed is False
    assert bundle_profile.toss_defer_metadata_lookup is False
    assert direct_profile.toss_defer_metadata_lookup is False
    assert bundle_profile.toss_resolve_company_query is False
    assert direct_profile.toss_resolve_company_query is True
    assert bundle_profile.broker_pdf_excerpt_limit == 0
    assert direct_profile.broker_pdf_excerpt_limit == 1
    assert bundle_profile.market_snapshot_candidate_limit == 1
    assert direct_profile.market_snapshot_candidate_limit is None
    assert bundle_profile.market_microstructure_timeout_seconds == 12.0
    assert direct_profile.market_microstructure_timeout_seconds == 30.0
    assert bundle_profile.policy_include_ecos is False
    assert direct_profile.policy_include_ecos is True
