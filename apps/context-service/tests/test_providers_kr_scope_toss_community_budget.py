from __future__ import annotations

from service.providers import kr as kr_provider

from kr_scope_toss_test_support import patch_toss_capture


def test_build_kr_community_scope_keeps_full_toss_budget_and_fallback(monkeypatch):
    captured_kwargs = patch_toss_capture(monkeypatch)

    kr_provider.build_kr_bundle("005930", "2026-05-23", scope="community")

    assert captured_kwargs["limit"] == 4
    assert captured_kwargs["total_budget_seconds"] is None
    assert captured_kwargs["step_timeout_seconds"] is None
    assert captured_kwargs["allow_public_html_fallback"] is True
    assert captured_kwargs["defer_comment_feed"] is False
    assert captured_kwargs["defer_metadata_lookup"] is False
