from __future__ import annotations

from typing import Any

from service.providers import kr as kr_provider

from kr_macro_linkage_scope_support import patch_kr_macro_linkage_scope_dependencies

POLICY_FEED_MARKER = "### 국내 정책 피드\n- 금통위 기준금리 동결"
US_MACRO_LINKAGE_MARKER = "### 미국 매크로 ↔ 국장 연동\n- DGS10 vs KOSPI beta -0.42"


def build_kr_bundle_with_macro_linkage_markers(
    monkeypatch,
    *,
    scope: str = "bundle",
) -> dict[str, Any]:
    patch_kr_macro_linkage_scope_dependencies(
        monkeypatch,
        skip={"fetch_korean_policy_feeds", "fetch_us_kr_macro_linkage"},
    )
    monkeypatch.setattr(
        kr_provider,
        "fetch_korean_policy_feeds",
        lambda *args, **kwargs: POLICY_FEED_MARKER,
    )
    monkeypatch.setattr(
        kr_provider,
        "fetch_us_kr_macro_linkage",
        lambda *args, **kwargs: US_MACRO_LINKAGE_MARKER,
    )

    return kr_provider.build_kr_bundle("005930", "2026-05-23", scope=scope)
