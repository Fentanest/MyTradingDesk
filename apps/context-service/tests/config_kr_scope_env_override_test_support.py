from __future__ import annotations

from service.config import get_kr_context_scope_profile


def load_kr_bundle_profile_with_env_override(monkeypatch):
    monkeypatch.setenv("CONTEXT_SERVICE_KR_BUNDLE_POLICY_INCLUDE_ECOS", "true")
    monkeypatch.setenv("CONTEXT_SERVICE_KR_BUNDLE_TOSS_TOTAL_BUDGET_SECONDS", "2.25")
    monkeypatch.setenv("CONTEXT_SERVICE_KR_BUNDLE_MARKET_SNAPSHOT_CANDIDATE_LIMIT", "3")
    return get_kr_context_scope_profile("bundle")
