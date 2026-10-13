from __future__ import annotations

from service.providers import kr as kr_provider


def install_kr_bundle_community_capture_fakes(
    monkeypatch,
    captured: dict[str, str] | None = None,
):
    if captured is None:
        captured = {}

    monkeypatch.setattr(
        kr_provider,
        "fetch_naver_finance_company_news",
        lambda ticker, *args, **kwargs: captured.setdefault("news", ticker) or "- news",
    )
    monkeypatch.setattr(
        kr_provider,
        "fetch_naver_stock_discussion",
        lambda ticker, *args, **kwargs: captured.setdefault("naver_discussion", ticker)
        or "- discussion",
    )
    monkeypatch.setattr(
        kr_provider,
        "fetch_thinkpool_stock_discussion",
        lambda ticker, *args, **kwargs: captured.setdefault("thinkpool_discussion", ticker)
        or "- thinkpool",
    )
    monkeypatch.setattr(
        kr_provider,
        "fetch_thinkpool_issue_news_report_snapshot",
        lambda ticker, *args, **kwargs: captured.setdefault("thinkpool_signal", ticker)
        or "- signal",
    )
    monkeypatch.setattr(
        kr_provider,
        "fetch_toss_stock_community",
        lambda ticker, company_query, *args, **kwargs: captured.setdefault("toss", ticker)
        or "- toss",
    )

    return captured
