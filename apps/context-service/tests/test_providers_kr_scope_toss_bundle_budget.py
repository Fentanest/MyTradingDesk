from __future__ import annotations

from service.providers import kr as kr_provider

from kr_scope_toss_test_support import patch_toss_capture


def test_build_kr_bundle_uses_faster_toss_budget_without_public_html_fallback(monkeypatch):
    captured_kwargs = patch_toss_capture(monkeypatch)

    kr_provider.build_kr_bundle("005930", "2026-05-23", scope="bundle")

    # 번들도 실제 게시물을 받는다. 다만 상한은 유지하고, 느린 HTML 폴백은 계속 막는다.
    assert captured_kwargs["limit"] == 3
    assert captured_kwargs["total_budget_seconds"] == 4.0
    assert captured_kwargs["step_timeout_seconds"] == 1.5
    assert captured_kwargs["allow_public_html_fallback"] is False
    assert captured_kwargs["defer_comment_feed"] is False
    assert captured_kwargs["defer_metadata_lookup"] is False
