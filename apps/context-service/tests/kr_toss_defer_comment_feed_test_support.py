from __future__ import annotations

from service.providers.adapters import kr_toss


def render_toss_community_with_deferred_comment_feed(
    monkeypatch,
) -> tuple[str, list[str]]:
    requested_urls: list[str] = []

    class _Response:
        def raise_for_status(self):
            return None

        def json(self):
            return {"result": {"guid": "subject-guid-123", "name": "삼성전자"}}

    def fake_get(url, *args, **kwargs):
        requested_urls.append(str(url))
        return _Response()

    monkeypatch.setattr(kr_toss.requests, "get", fake_get)
    monkeypatch.delenv("TOSSINVEST_COMMUNITY_EXPORT_DIR", raising=False)
    monkeypatch.delenv("TOSSINVEST_COMMUNITY_EXPORT_PATH", raising=False)
    monkeypatch.delenv("TOSSINVEST_COMMUNITY_HTML", raising=False)

    rendered = kr_toss.fetch_toss_stock_community(
        "005930.KS",
        "삼성전자",
        limit=1,
        total_budget_seconds=2.0,
        step_timeout_seconds=1.0,
        allow_public_html_fallback=False,
        defer_comment_feed=True,
    )
    return rendered, requested_urls
