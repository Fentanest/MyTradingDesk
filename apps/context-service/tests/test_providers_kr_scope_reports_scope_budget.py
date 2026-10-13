from __future__ import annotations

from service.providers import kr as kr_provider

from kr_scope_test_support import patch_kr_scope_dependencies


def test_build_kr_reports_scope_uses_full_broker_report_limit(monkeypatch):
    patch_kr_scope_dependencies(monkeypatch, skip={"get_broker_reports"})

    captured_kwargs: dict[str, object] = {}

    def fake_broker_reports(*args, **kwargs):
        captured_kwargs.update(kwargs)
        return ""

    monkeypatch.setattr(kr_provider, "get_broker_reports", fake_broker_reports)

    kr_provider.build_kr_bundle("005930", "2026-05-23", scope="reports")

    assert captured_kwargs["limit"] == 3
    assert captured_kwargs["pdf_excerpt_limit"] == 1
