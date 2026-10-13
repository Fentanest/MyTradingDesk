from __future__ import annotations

from service.providers.adapters import kr_toss


def render_toss_community_with_deferred_metadata_lookup(monkeypatch) -> str:
    def fail_get(*args, **kwargs):
        raise AssertionError("network should be skipped")

    monkeypatch.setattr(kr_toss.requests, "get", fail_get)
    monkeypatch.delenv("TOSSINVEST_COMMUNITY_EXPORT_DIR", raising=False)
    monkeypatch.delenv("TOSSINVEST_COMMUNITY_EXPORT_PATH", raising=False)
    monkeypatch.delenv("TOSSINVEST_COMMUNITY_HTML", raising=False)

    return kr_toss.fetch_toss_stock_community(
        "005930.KS",
        "삼성전자",
        limit=1,
        defer_comment_feed=True,
        defer_metadata_lookup=True,
    )
