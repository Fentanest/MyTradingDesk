from __future__ import annotations

from collections.abc import Callable, Iterable

from app_context_support import (
    KR_SCOPE_CONTENT_PROVIDER_NAMES,
    KR_SCOPE_REFERENCE_PROVIDER_NAMES,
    patch_kr_scope_noops,
)
from service.providers import kr as kr_provider


def patch_kr_scope_dependencies(
    monkeypatch,
    *,
    resolve_company_query: Callable[[str], str] | None = lambda ticker: "삼성전자",
    skip: Iterable[str] = (),
) -> None:
    if resolve_company_query is not None:
        monkeypatch.setattr(kr_provider, "_resolve_company_query", resolve_company_query)
    patch_kr_scope_noops(
        monkeypatch,
        KR_SCOPE_CONTENT_PROVIDER_NAMES,
        skip=skip,
    )
    patch_kr_scope_noops(
        monkeypatch,
        KR_SCOPE_REFERENCE_PROVIDER_NAMES,
        skip=skip,
    )
