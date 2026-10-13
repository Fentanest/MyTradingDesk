from __future__ import annotations

from service.providers import kr as kr_provider

from kr_scope_reports_fallback_test_support import install_empty_kr_bundle_report_fakes


def test_build_kr_bundle_uses_metadata_only_earnings_call_fallback(monkeypatch):
    install_empty_kr_bundle_report_fakes(monkeypatch)
    monkeypatch.setattr(
        kr_provider,
        "fetch_thinkpool_issue_news_report_snapshot",
        lambda *args, **kwargs: "",
    )

    captured_kwargs: dict[str, object] = {}

    def fake_earnings_call(*args, **kwargs):
        captured_kwargs.update(kwargs)
        return ""

    monkeypatch.setattr(kr_provider, "get_earnings_call_transcript", fake_earnings_call)

    kr_provider.build_kr_bundle("005930", "2026-05-23", scope="bundle")

    assert captured_kwargs["include_fallback_body"] is False
    assert captured_kwargs["fallback_max_headings"] == 3
    assert captured_kwargs["fallback_max_paragraphs"] == 4

