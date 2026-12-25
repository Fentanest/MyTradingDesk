from __future__ import annotations

import json
from typing import Any

from mtd_shared.kr_naver_core import (
    extract_naver_discussion_api_posts,
    find_naver_discussion_payload,
    format_naver_company_news,
    naver_discussion_api_headers,
    naver_discussion_api_params,
    next_naver_discussion_offset,
    parse_naver_discussion_legacy_detail,
    parse_naver_discussion_legacy_list,
    parse_naver_finance_company_news_api,
    render_naver_discussion_legacy_posts,
    render_naver_stock_discussion_posts,
)

from .kr_web_common import fetch_text, request_text, stock_code_from_ticker

NAVER_DISCUSSION_API_URL = "https://stock.naver.com/api/community/discussion/posts"
NAVER_BOARD_URL = "https://finance.naver.com/item/board.naver"
NAVER_BOARD_READ_URL = "https://finance.naver.com/item/board_read.naver"
NAVER_BOARD_DETAIL_URL = "https://m.stock.naver.com/pc/domestic/stock/{code}/discussion/{nid}"
NAVER_DISCUSSION_DETAIL_URL = "https://stock.naver.com/domestic/stock/{code}/discussion/{nid}"
NAVER_FINANCE_NEWS_API_URL = "https://stock.naver.com/api/domestic/detail/news"


def fetch_naver_finance_company_news(
    ticker: str,
    start_date: str | None = None,
    end_date: str | None = None,
    *,
    limit: int = 8,
    body_fetch_limit: int | None = None,
    list_timeout_seconds: float = 6.0,
) -> str:
    stock_code = stock_code_from_ticker(ticker)
    if not stock_code:
        return f"<domestic media unavailable: unsupported ticker format {ticker}>"

    # The former finance.naver.com iframe now returns 410. This is the
    # anonymous read endpoint used by the current Npay stock news page.
    try:
        payload = json.loads(fetch_text(
            NAVER_FINANCE_NEWS_API_URL,
            params={"itemCode": stock_code, "page": 1, "pageSize": max(1, min(limit, 100))},
            headers={"Referer": f"https://stock.naver.com/domestic/stock/{stock_code}/news"},
            timeout=list_timeout_seconds,
        ))
    except Exception as exc:
        return f"<domestic media unavailable: {type(exc).__name__}>"

    entries = parse_naver_finance_company_news_api(payload, limit=limit)
    if not entries:
        return f"<no domestic media items found for {ticker}>"
    body_limit = 4 if body_fetch_limit is None else max(0, body_fetch_limit)
    return format_naver_company_news(ticker, entries, body_limit=body_limit)


def _find_naver_discussion_payload(obj: Any) -> dict[str, Any] | None:
    return find_naver_discussion_payload(obj)


def _naver_discussion_api_headers(stock_code: str) -> dict[str, str]:
    return naver_discussion_api_headers(stock_code)


def _naver_discussion_api_params(
    stock_code: str,
    *,
    page_size: int,
    last_offset: str | None = None,
) -> dict[str, str]:
    return naver_discussion_api_params(
        stock_code,
        page_size=page_size,
        last_offset=last_offset,
    )


def _fetch_naver_stock_discussion_api_posts(stock_code: str, *, limit: int) -> list[dict[str, Any]]:
    page_size = min(max(limit * 2, 10), 30)
    posts: list[dict[str, Any]] = []
    seen_ids: set[str] = set()
    last_offset: str | None = None

    for _ in range(4):
        response = request_text(
            NAVER_DISCUSSION_API_URL,
            params=_naver_discussion_api_params(stock_code, page_size=page_size, last_offset=last_offset),
            headers=_naver_discussion_api_headers(stock_code),
            timeout=6,
        )
        response.raise_for_status()
        payload = response.json()
        batch = payload.get("posts") if isinstance(payload, dict) else None
        if not isinstance(batch, list) or not batch:
            break

        remaining = limit - len(posts)
        if remaining <= 0:
            return posts
        posts.extend(
            extract_naver_discussion_api_posts(
                payload,
                stock_code=stock_code,
                seen_ids=seen_ids,
                limit=remaining,
            )
        )
        if len(posts) >= limit:
            return posts

        next_offset = next_naver_discussion_offset(payload, last_offset)
        if next_offset is None:
            break
        last_offset = next_offset

    return posts


def _render_naver_stock_discussion_posts(ticker: str, posts: list[dict[str, Any]]) -> str:
    return render_naver_stock_discussion_posts(ticker, posts)


def _fetch_naver_stock_discussion_legacy(ticker: str, *, limit: int = 8) -> str:
    stock_code = stock_code_from_ticker(ticker)
    if not stock_code:
        return f"<Naver discussion unavailable: unsupported ticker format {ticker}>"

    try:
        list_html = fetch_text(NAVER_BOARD_URL, params={"code": stock_code, "page": 1}, timeout=6)
    except Exception as exc:
        return f"<Naver discussion unavailable: {type(exc).__name__}>"

    nids = parse_naver_discussion_legacy_list(list_html, stock_code=stock_code)
    if not nids:
        return f"<no Naver discussion entries found for {ticker}>"

    details: list[tuple[str, dict[str, str]]] = []
    for nid in nids:
        try:
            detail_html = fetch_text(NAVER_BOARD_DETAIL_URL.format(code=stock_code, nid=nid), timeout=4)
        except Exception:
            continue
        detail = parse_naver_discussion_legacy_detail(detail_html)
        if not detail:
            continue
        details.append((nid, detail))
        if len(details) >= limit:
            break

    return render_naver_discussion_legacy_posts(
        ticker,
        stock_code,
        details,
        board_read_url=NAVER_BOARD_READ_URL,
        limit=limit,
    )


def fetch_naver_stock_discussion(ticker: str, *, limit: int = 8) -> str:
    stock_code = stock_code_from_ticker(ticker)
    if not stock_code:
        return f"<Naver discussion unavailable: unsupported ticker format {ticker}>"

    try:
        posts = _fetch_naver_stock_discussion_api_posts(stock_code, limit=limit)
    except Exception:
        posts = []

    if posts:
        return _render_naver_stock_discussion_posts(ticker, posts)

    return _fetch_naver_stock_discussion_legacy(ticker, limit=limit)
