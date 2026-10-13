from __future__ import annotations

from service.providers.adapters import kr_thinkpool

from kr_thinkpool_snapshot_test_support import install_thinkpool_snapshot_common_fakes


def render_thinkpool_snapshot(
    monkeypatch,
    *,
    headline_date: str,
    headline_sn: int | None = None,
    modules_fetch=None,
    ticker: str = "005930.KS",
    headline_limit: int = 10,
    module_limit: int = 5,
    include_modules: bool = True,
) -> str:
    install_thinkpool_snapshot_common_fakes(
        monkeypatch,
        headline_date=headline_date,
        headline_sn=headline_sn,
    )
    if modules_fetch is not None:
        monkeypatch.setattr(kr_thinkpool, "_fetch_thinkpool_modules", modules_fetch)
    return kr_thinkpool.fetch_thinkpool_issue_news_report_snapshot(
        ticker,
        headline_limit=headline_limit,
        module_limit=module_limit,
        include_modules=include_modules,
    )
