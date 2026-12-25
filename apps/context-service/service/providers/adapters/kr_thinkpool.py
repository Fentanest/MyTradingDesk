from __future__ import annotations

import time
from concurrent.futures import ThreadPoolExecutor
from typing import Any

from mtd_shared.kr_thinkpool_core import (
    format_thinkpool_issue_news_report_snapshot,
    format_thinkpool_stock_discussion,
    parse_thinkpool_discussion_detail,
    parse_thinkpool_discussion_list,
)

from .kr_web_common import fetch_json, fetch_text, stock_code_from_ticker

THINKPOOL_ANALYSIS_SUMMARY_URL = "https://api.thinkpool.com/item/analysis/summary"
THINKPOOL_ANALYSIS_UPJONG_URL = "https://api.thinkpool.com/item/analysis/upjong"
THINKPOOL_ISSUE_KEYWORD_URL = "https://api.thinkpool.com/item/issue/keywordList"
THINKPOOL_ANALYSIS_MODULE_URL = "https://api.thinkpool.com/item/analysis/module"
THINKPOOL_DISCUSSION_LIST_URL = "https://m.thinkpool.com/bbs/itemanal/list/stock_bbs.do"
THINKPOOL_DISCUSSION_DETAIL_URL = "https://m.thinkpool.com/stockDiscuss/{code}/cont/{sn}"
THINKPOOL_DISCUSSION_DETAIL_TOTAL_BUDGET_SECONDS = 4.0
THINKPOOL_ITEM_URL = "https://www.thinkpool.com/item/{code}"


def _fetch_thinkpool_payload(
    stock_code: str,
    url: str,
    *,
    extra_params: dict[str, Any] | None = None,
) -> Any:
    params: dict[str, Any] = {"code": stock_code}
    if extra_params:
        params.update(extra_params)
    return fetch_json(
        url,
        params=params,
        headers={"Referer": f"https://www.thinkpool.com/item/{stock_code}"},
        timeout=6,
    )


def _fetch_thinkpool_dict_payload(stock_code: str, url: str) -> dict[str, Any]:
    payload = _fetch_thinkpool_payload(stock_code, url)
    if not isinstance(payload, dict):
        return {}
    return payload


def _fetch_thinkpool_list_payload(
    stock_code: str,
    url: str,
    *,
    extra_params: dict[str, Any] | None = None,
) -> list[dict[str, Any]]:
    payload = _fetch_thinkpool_payload(stock_code, url, extra_params=extra_params)
    if not isinstance(payload, list):
        return []
    return [item for item in payload if isinstance(item, dict)]


def _fetch_thinkpool_issue_keywords(stock_code: str) -> list[dict[str, Any]]:
    return _fetch_thinkpool_list_payload(stock_code, THINKPOOL_ISSUE_KEYWORD_URL)


def _fetch_thinkpool_analysis_summary(stock_code: str) -> dict[str, Any]:
    return _fetch_thinkpool_dict_payload(stock_code, THINKPOOL_ANALYSIS_SUMMARY_URL)


def _fetch_thinkpool_upjong(stock_code: str) -> dict[str, Any]:
    return _fetch_thinkpool_dict_payload(stock_code, THINKPOOL_ANALYSIS_UPJONG_URL)


def _fetch_thinkpool_modules(stock_code: str) -> list[dict[str, Any]]:
    return _fetch_thinkpool_list_payload(
        stock_code,
        THINKPOOL_ANALYSIS_MODULE_URL,
        extra_params={"pno": 1},
    )


def fetch_thinkpool_issue_news_report_snapshot(
    ticker: str,
    *,
    headline_limit: int = 5,
    module_limit: int = 3,
    keyword_limit: int = 8,
    include_modules: bool = True,
) -> str:
    stock_code = stock_code_from_ticker(ticker)
    if not stock_code:
        return f"<ThinkPool snapshot unavailable: unsupported ticker format {ticker}>"

    errors: list[str] = []
    upjong: dict[str, Any] = {}
    summary: dict[str, Any] = {}
    keywords: list[dict[str, Any]] = []
    modules: list[dict[str, Any]] = []

    fetchers = {
        "upjong": _fetch_thinkpool_upjong,
        "summary": _fetch_thinkpool_analysis_summary,
        "issues": _fetch_thinkpool_issue_keywords,
    }
    if include_modules and module_limit > 0:
        fetchers["modules"] = _fetch_thinkpool_modules
    results: dict[str, Any] = {}
    with ThreadPoolExecutor(max_workers=len(fetchers)) as executor:
        future_map = {
            name: executor.submit(fetcher, stock_code)
            for name, fetcher in fetchers.items()
        }
        for name, future in future_map.items():
            try:
                results[name] = future.result()
            except Exception as exc:
                errors.append(f"{name}:{type(exc).__name__}")

    upjong = results.get("upjong") if isinstance(results.get("upjong"), dict) else {}
    summary = results.get("summary") if isinstance(results.get("summary"), dict) else {}
    keywords = results.get("issues") if isinstance(results.get("issues"), list) else []
    modules = results.get("modules") if isinstance(results.get("modules"), list) else []

    return format_thinkpool_issue_news_report_snapshot(
        ticker,
        upjong=upjong,
        summary=summary,
        keywords=keywords,
        modules=modules,
        errors=errors,
        headline_limit=headline_limit,
        module_limit=module_limit,
        keyword_limit=keyword_limit,
        item_url=THINKPOOL_ITEM_URL.format(code=stock_code),
        include_links=True,
    )


def _parse_thinkpool_discussion_list(html_text: str) -> list[dict[str, str]]:
    return parse_thinkpool_discussion_list(html_text)


def _fetch_thinkpool_discussion_detail(stock_code: str, sn: str, *, timeout: float = 4) -> dict[str, str]:
    html_text = fetch_text(
        THINKPOOL_DISCUSSION_DETAIL_URL.format(code=stock_code, sn=sn),
        headers={"Referer": f"https://m.thinkpool.com/bbs/itemanal/list/stock_bbs.do?code={stock_code}"},
        timeout=timeout,
    )
    return parse_thinkpool_discussion_detail(html_text)


def fetch_thinkpool_stock_discussion(
    ticker: str,
    *,
    limit: int = 6,
    detail_limit: int = 4,
) -> str:
    stock_code = stock_code_from_ticker(ticker)
    if not stock_code:
        return f"<ThinkPool discussion unavailable: unsupported ticker format {ticker}>"

    try:
        html_text = fetch_text(
            THINKPOOL_DISCUSSION_LIST_URL,
            params={"code": stock_code},
            headers={"Referer": f"https://www.thinkpool.com/item/{stock_code}"},
            timeout=6,
        )
    except Exception as exc:
        return f"<ThinkPool discussion unavailable: {type(exc).__name__}>"

    entries = _parse_thinkpool_discussion_list(html_text)
    if not entries:
        return f"<no ThinkPool discussion entries found for {ticker}>"

    details: list[dict[str, str]] = []
    rendered = 0
    started_at = time.monotonic()
    for entry in entries:
        detail: dict[str, str] = {}
        remaining_budget = THINKPOOL_DISCUSSION_DETAIL_TOTAL_BUDGET_SECONDS - (time.monotonic() - started_at)
        if rendered < detail_limit and remaining_budget > 0:
            try:
                detail = _fetch_thinkpool_discussion_detail(
                    entry["code"],
                    entry["sn"],
                    timeout=min(4.0, max(0.5, remaining_budget)),
                )
            except Exception:
                detail = {}
        details.append(detail)
        rendered += 1
        if rendered >= limit:
            break

    return format_thinkpool_stock_discussion(
        ticker,
        entries[:rendered],
        details=details,
        detail_url_template=THINKPOOL_DISCUSSION_DETAIL_URL,
        limit=limit,
    )
