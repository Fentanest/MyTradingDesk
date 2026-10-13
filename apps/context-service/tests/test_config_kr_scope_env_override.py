from config_kr_scope_env_override_test_support import (
    load_kr_bundle_profile_with_env_override,
)


def test_kr_bundle_profile_allows_env_override(monkeypatch):
    profile = load_kr_bundle_profile_with_env_override(monkeypatch)

    assert profile.policy_include_ecos is True
    assert profile.toss_total_budget_seconds == 2.25
    assert profile.market_snapshot_candidate_limit == 3
