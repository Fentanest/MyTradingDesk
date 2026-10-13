from __future__ import annotations

from service.providers import kr as kr_provider

from kr_scope_test_support import patch_kr_scope_dependencies


def patch_toss_capture(monkeypatch, *, resolve_company_query=None) -> dict[str, object]:
    kwargs_capture: dict[str, object] = {}

    patch_kr_scope_dependencies(
        monkeypatch,
        resolve_company_query=resolve_company_query,
        skip={"fetch_toss_stock_community"},
    )

    def fake_toss(*args, **kwargs):
        kwargs_capture.update(kwargs)
        return ""

    monkeypatch.setattr(kr_provider, "fetch_toss_stock_community", fake_toss)
    return kwargs_capture
