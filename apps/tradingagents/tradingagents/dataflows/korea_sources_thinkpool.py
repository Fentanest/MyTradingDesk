from __future__ import annotations

from collections.abc import Callable
from typing import Any

from mtd_shared.kr_thinkpool_core import (
    format_thinkpool_issue_news_report_snapshot,
    format_thinkpool_stock_discussion,
    parse_thinkpool_discussion_detail,
    parse_thinkpool_discussion_list,
)


def _fetch_thinkpool_payload(
    stock_code: str,
    url: str,
    *,
    fetch_json: Callable[..., Any],
    extra_params: dict[str, Any] | None = None,
) -> Any:
    params: dict[str, Any] = {"code": stock_code}
    if extra_params:
        params.update(extra_params)
    return fetch_json(
        url,
        params=params,
        headers={"Referer": f"https://www.thinkpool.com/item/{stock_code}"},
    )


def _fetch_thinkpool_dict(
    stock_code: str, url: str, *, fetch_json: Callable[..., Any],
    extra_params: dict[str, Any] | None = None,
) -> dict[str, Any]:
    payload = _fetch_thinkpool_payload(
        stock_code, url, fetch_json=fetch_json, extra_params=extra_params
    )
    return payload if isinstance(payload, dict) else {}


def _fetch_thinkpool_list(
    stock_code: str, url: str, *, fetch_json: Callable[..., Any],
    extra_params: dict[str, Any] | None = None,
) -> list[dict[str, Any]]:
    payload = _fetch_thinkpool_payload(
        stock_code, url, fetch_json=fetch_json, extra_params=extra_params
    )
    if not isinstance(payload, list):
        return []
    return [item for item in payload if isinstance(item, dict)]


def _fetch_thinkpool_issue_keywords(
    stock_code: str,
    *,
    fetch_json: Callable[..., Any],
    thinkpool_issue_keyword_url: str,
) -> list[dict[str, Any]]:
    return _fetch_thinkpool_list(
        stock_code,
        thinkpool_issue_keyword_url,
        fetch_json=fetch_json,
    )


def _fetch_thinkpool_analysis_summary(
    stock_code: str,
    *,
    fetch_json: Callable[..., Any],
    thinkpool_analysis_summary_url: str,
) -> dict[str, Any]:
    return _fetch_thinkpool_dict(
        stock_code,
        thinkpool_analysis_summary_url,
        fetch_json=fetch_json,
    )


def _fetch_thinkpool_upjong(
    stock_code: str,
    *,
    fetch_json: Callable[..., Any],
    thinkpool_analysis_upjong_url: str,
) -> dict[str, Any]:
    return _fetch_thinkpool_dict(
        stock_code,
        thinkpool_analysis_upjong_url,
        fetch_json=fetch_json,
    )


def _fetch_thinkpool_modules(
    stock_code: str,
    *,
    fetch_json: Callable[..., Any],
    thinkpool_analysis_module_url: str,
) -> list[dict[str, Any]]:
    return _fetch_thinkpool_list(
        stock_code,
        thinkpool_analysis_module_url,
        fetch_json=fetch_json,
        extra_params={"pno": 1},
    )


def fetch_thinkpool_issue_news_report_snapshot(
    ticker: str,
    *,
    headline_limit: int = 5,
    module_limit: int = 3,
    keyword_limit: int = 8,
    fetch_json: Callable[..., Any],
    normalize_text: Callable[[str], str],
    truncate_text: Callable[[str], str],
    stock_code_from_ticker: Callable[[str], str | None],
    thinkpool_issue_keyword_url: str,
    thinkpool_analysis_summary_url: str,
    thinkpool_analysis_upjong_url: str,
    thinkpool_analysis_module_url: str,
) -> str:
    stock_code = stock_code_from_ticker(ticker)
    if not stock_code:
        return f"<ThinkPool snapshot unavailable: unsupported ticker format {ticker}>"

    errors: list[str] = []

    try:
        upjong = _fetch_thinkpool_upjong(
            stock_code,
            fetch_json=fetch_json,
            thinkpool_analysis_upjong_url=thinkpool_analysis_upjong_url,
        )
    except Exception as exc:
        upjong = {}
        errors.append(f"upjong:{type(exc).__name__}")

    try:
        summary = _fetch_thinkpool_analysis_summary(
            stock_code,
            fetch_json=fetch_json,
            thinkpool_analysis_summary_url=thinkpool_analysis_summary_url,
        )
    except Exception as exc:
        summary = {}
        errors.append(f"summary:{type(exc).__name__}")

    try:
        keywords = _fetch_thinkpool_issue_keywords(
            stock_code,
            fetch_json=fetch_json,
            thinkpool_issue_keyword_url=thinkpool_issue_keyword_url,
        )
    except Exception as exc:
        keywords = []
        errors.append(f"issues:{type(exc).__name__}")

    try:
        modules = _fetch_thinkpool_modules(
            stock_code,
            fetch_json=fetch_json,
            thinkpool_analysis_module_url=thinkpool_analysis_module_url,
        )
    except Exception as exc:
        modules = []
        errors.append(f"modules:{type(exc).__name__}")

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
        include_links=False,
        normalize_text=normalize_text,
        truncate_text=truncate_text,
    )


def _parse_thinkpool_discussion_list(
    html_text: str,
    *,
    normalize_text: Callable[[str], str],
) -> list[dict[str, str]]:
    return parse_thinkpool_discussion_list(html_text, normalize_text=normalize_text)


def _fetch_thinkpool_discussion_detail(
    stock_code: str,
    sn: str,
    *,
    fetch_text: Callable[..., str],
    truncate_text: Callable[[str], str],
    safe_date: Callable[[str], str],
    thinkpool_discussion_detail_url: str,
) -> dict[str, str]:
    html_text = fetch_text(
        thinkpool_discussion_detail_url.format(code=stock_code, sn=sn),
        headers={"Referer": f"https://m.thinkpool.com/bbs/itemanal/list/stock_bbs.do?code={stock_code}"},
    )
    return parse_thinkpool_discussion_detail(
        html_text,
        truncate_text=truncate_text,
        safe_date=safe_date,
    )


def fetch_thinkpool_stock_discussion(
    ticker: str,
    *,
    limit: int = 6,
    detail_limit: int = 4,
    fetch_text: Callable[..., str],
    normalize_text: Callable[[str], str],
    truncate_text: Callable[[str], str],
    safe_date: Callable[[str], str],
    stock_code_from_ticker: Callable[[str], str | None],
    thinkpool_discussion_list_url: str,
    thinkpool_discussion_detail_url: str,
) -> str:
    stock_code = stock_code_from_ticker(ticker)
    if not stock_code:
        return f"<ThinkPool discussion unavailable: unsupported ticker format {ticker}>"

    try:
        html_text = fetch_text(
            thinkpool_discussion_list_url,
            params={"code": stock_code},
            headers={"Referer": f"https://www.thinkpool.com/item/{stock_code}"},
        )
    except Exception as exc:
        return f"<ThinkPool discussion unavailable: {type(exc).__name__}>"

    entries = _parse_thinkpool_discussion_list(html_text, normalize_text=normalize_text)
    if not entries:
        return f"<no ThinkPool discussion entries found for {ticker}>"

    details: list[dict[str, str]] = []
    rendered = 0
    for entry in entries:
        detail: dict[str, str] = {}
        if rendered < detail_limit:
            try:
                detail = _fetch_thinkpool_discussion_detail(
                    entry["code"],
                    entry["sn"],
                    fetch_text=fetch_text,
                    truncate_text=truncate_text,
                    safe_date=safe_date,
                    thinkpool_discussion_detail_url=thinkpool_discussion_detail_url,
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
        detail_url_template=thinkpool_discussion_detail_url,
        limit=limit,
    )
