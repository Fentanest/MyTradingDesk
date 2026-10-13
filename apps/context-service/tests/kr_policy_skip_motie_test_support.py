from __future__ import annotations

from service.providers.adapters import kr_policy

from kr_policy_test_support import patch_policy_sources


def render_policy_feeds_without_motie(monkeypatch) -> str:
    patch_policy_sources(monkeypatch)
    return kr_policy.fetch_korean_policy_feeds(
        "2026-05-23",
        limit_per_source=2,
        include_ecos=False,
        include_motie=False,
    )
