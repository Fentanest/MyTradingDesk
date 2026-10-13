from __future__ import annotations

from collections.abc import Callable, Iterable

from service.providers import kr as kr_provider

from kr_scope_content_noop_support import patch_kr_scope_content_noops
from kr_scope_reference_noop_support import patch_kr_scope_reference_noops


def patch_kr_scope_dependencies(
    monkeypatch,
    *,
    resolve_company_query: Callable[[str], str] | None = lambda ticker: "삼성전자",
    skip: Iterable[str] = (),
) -> None:
    if resolve_company_query is not None:
        monkeypatch.setattr(kr_provider, "_resolve_company_query", resolve_company_query)
    patch_kr_scope_content_noops(monkeypatch, skip=skip)
    patch_kr_scope_reference_noops(monkeypatch, skip=skip)
