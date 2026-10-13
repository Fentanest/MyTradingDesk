from __future__ import annotations

from service.providers import kr as kr_provider

from kr_scope_reports_limits_test_support import patch_kr_scope_bundle_dependencies


def test_build_kr_bundle_uses_shallower_note_section_limits(monkeypatch):
    patch_kr_scope_bundle_dependencies(monkeypatch)
    monkeypatch.setattr(kr_provider, "get_recent_periodic_report_body_dart", lambda *args, **kwargs: "")

    captured_kwargs: dict[str, object] = {}

    def fake_note_sections(*args, **kwargs):
        captured_kwargs.update(kwargs)
        return ""

    monkeypatch.setattr(kr_provider, "get_prioritized_note_sections_dart", fake_note_sections)

    kr_provider.build_kr_bundle("005930", "2026-05-23", scope="bundle")

    assert captured_kwargs["max_sections"] == 8
    assert captured_kwargs["max_paragraphs"] == 10
