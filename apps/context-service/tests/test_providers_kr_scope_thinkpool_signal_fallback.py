from __future__ import annotations

from service.providers import kr as kr_provider

from kr_scope_reports_fallback_test_support import install_empty_kr_bundle_report_fakes


def test_build_kr_bundle_uses_shallower_thinkpool_signal_settings(monkeypatch):
    install_empty_kr_bundle_report_fakes(monkeypatch)
    monkeypatch.setattr(kr_provider, "get_earnings_call_transcript", lambda *args, **kwargs: "")

    captured_kwargs: dict[str, object] = {}

    def fake_signal(*args, **kwargs):
        captured_kwargs.update(kwargs)
        return ""

    monkeypatch.setattr(kr_provider, "fetch_thinkpool_issue_news_report_snapshot", fake_signal)

    kr_provider.build_kr_bundle("005930", "2026-05-23", scope="bundle")

    assert captured_kwargs["headline_limit"] == 4
    assert captured_kwargs["module_limit"] == 0
    assert captured_kwargs["include_modules"] is False

