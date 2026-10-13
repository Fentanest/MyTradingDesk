from __future__ import annotations

from typing import Any

from service.providers import kr as kr_provider

from kr_macro_linkage_scope_support import patch_kr_macro_linkage_scope_dependencies

DOMESTIC_MEDIA_MARKER = "### SK하이닉스 2분기 영업익 60조… 사상 최대 실적"
GLOBAL_WIRE_MARKER = "### SK Hynix posts sixfold rise in Q2 profit, misses forecasts"


def build_kr_bundle_with_global_wire_markers(
    monkeypatch,
    *,
    scope: str = "bundle",
    global_wire: str = GLOBAL_WIRE_MARKER,
) -> dict[str, Any]:
    patch_kr_macro_linkage_scope_dependencies(
        monkeypatch,
        skip={"fetch_naver_finance_company_news", "fetch_global_wire_news"},
    )
    monkeypatch.setattr(
        kr_provider,
        "fetch_naver_finance_company_news",
        lambda *args, **kwargs: DOMESTIC_MEDIA_MARKER,
    )
    monkeypatch.setattr(
        kr_provider,
        "fetch_global_wire_news",
        lambda *args, **kwargs: global_wire,
    )

    return kr_provider.build_kr_bundle("000660", "2026-07-29", scope=scope)
