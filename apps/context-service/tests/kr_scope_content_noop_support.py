from __future__ import annotations

from collections.abc import Iterable

from kr_scope_noop_callable_support import noop_kr_scope_provider
from service.providers import kr as kr_provider

_CONTENT_PROVIDER_NAMES = (
    "fetch_naver_finance_company_news",
    "fetch_global_wire_news",
    "fetch_kr_index_context",
    "fetch_naver_stock_discussion",
    "fetch_thinkpool_stock_discussion",
    "fetch_thinkpool_issue_news_report_snapshot",
    "fetch_toss_stock_community",
)
def patch_kr_scope_content_noops(monkeypatch, *, skip: Iterable[str] = ()) -> None:
    skipped = set(skip)
    for name in _CONTENT_PROVIDER_NAMES:
        if name in skipped:
            continue
        monkeypatch.setattr(kr_provider, name, noop_kr_scope_provider)
