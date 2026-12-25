from __future__ import annotations

from collections.abc import Callable
from typing import Any

from mtd_shared.kr_naver_core import (
    extract_naver_discussion_api_posts,
    extract_naver_finance_article_body,
    find_naver_discussion_payload,
    format_naver_company_news,
    naver_discussion_api_headers,
    naver_discussion_api_params,
    next_naver_discussion_offset,
    parse_naver_discussion_legacy_detail,
    parse_naver_discussion_legacy_list,
    parse_naver_finance_company_news_html,
    render_naver_discussion_legacy_posts,
    render_naver_stock_discussion_posts,
)
from mtd_shared.kr_web_common import (
    extract_naver_editor_text,
    extract_naver_mobile_link,
)


def _extract_naver_mobile_link(href: str, *, naver_mobile_news_url: str) -> str:
    return extract_naver_mobile_link(href, naver_mobile_news_url=naver_mobile_news_url)


def _extract_naver_news_body(
    url: str,
    *,
    fetch_text: Callable[..., str],
    normalize_text: Callable[[str], str],
) -> str:
    try:
        text = fetch_text(url)
    except Exception as exc:
        return f"<domestic article body unavailable: {type(exc).__name__}>"
    body = extract_naver_finance_article_body(text, normalize_text=normalize_text)
    if body is None:
        return "<domestic article body unavailable: article block missing>"
    return body[:900] if body else "<domestic article body unavailable: empty article>"


def fetch_naver_finance_company_news(
    ticker: str,
    start_date: str | None = None,
    end_date: str | None = None,
    *,
    limit: int = 8,
    fetch_text: Callable[..., str],
    normalize_text: Callable[[str], str],
    stock_code_from_ticker: Callable[[str], str | None],
    naver_finance_news_iframe_url: str,
    naver_mobile_news_url: str,
) -> str:
    del start_date, end_date

    stock_code = stock_code_from_ticker(ticker)
    if not stock_code:
        return f"<domestic media unavailable: unsupported ticker format {ticker}>"

    try:
        text = fetch_text(
            naver_finance_news_iframe_url,
            params={"code": stock_code, "page": "", "clusterId": ""},
            headers={"Referer": f"https://finance.naver.com/item/news.naver?code={stock_code}"},
        )
    except Exception as exc:
        return f"<domestic media unavailable: {type(exc).__name__}>"

    entries = parse_naver_finance_company_news_html(
        text,
        naver_mobile_news_url=naver_mobile_news_url,
        normalize_text=normalize_text,
    )
    if not entries:
        return f"<no domestic media items found for {ticker}>"

    selected = entries[:limit]
    body_limit = min(limit, 4)
    for count, entry in enumerate(selected):
        if count < body_limit:
            entry["body"] = _extract_naver_news_body(
                entry["link"],
                fetch_text=fetch_text,
                normalize_text=normalize_text,
            )
    return format_naver_company_news(ticker, selected, body_limit=body_limit)


def _find_naver_discussion_payload(obj: Any) -> dict[str, Any] | None:
    return find_naver_discussion_payload(obj)


def _extract_naver_editor_text(raw_json: str, *, normalize_text: Callable[[str], str]) -> str:
    return extract_naver_editor_text(raw_json, normalize_text=normalize_text)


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


def _fetch_naver_stock_discussion_api_posts(
    stock_code: str,
    *,
    limit: int,
    request_text: Callable[..., Any],
    naver_discussion_api_url: str,
) -> list[dict[str, Any]]:
    page_size = min(max(limit * 2, 10), 30)
    posts: list[dict[str, Any]] = []
    seen_ids: set[str] = set()
    last_offset: str | None = None

    for _ in range(4):
        response = request_text(
            naver_discussion_api_url,
            params=_naver_discussion_api_params(stock_code, page_size=page_size, last_offset=last_offset),
            headers=_naver_discussion_api_headers(stock_code),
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


def _render_naver_stock_discussion_posts(
    ticker: str,
    posts: list[dict[str, Any]],
    *,
    normalize_text: Callable[[str], str],
    safe_date: Callable[[str], str],
    naver_discussion_detail_url: str,
) -> str:
    return render_naver_stock_discussion_posts(
        ticker,
        posts,
        normalize_text=normalize_text,
        safe_date=safe_date,
        extract_editor_text=lambda raw_json: _extract_naver_editor_text(
            raw_json,
            normalize_text=normalize_text,
        ),
        detail_url_template=naver_discussion_detail_url,
    )


def _fetch_naver_stock_discussion_legacy(
    ticker: str,
    *,
    limit: int,
    fetch_text: Callable[..., str],
    stock_code_from_ticker: Callable[[str], str | None],
    normalize_text: Callable[[str], str],
    safe_date: Callable[[str], str],
    naver_board_url: str,
    naver_board_read_url: str,
    naver_board_detail_url: str,
) -> str:
    stock_code = stock_code_from_ticker(ticker)
    if not stock_code:
        return f"<Naver discussion unavailable: unsupported ticker format {ticker}>"

    try:
        list_html = fetch_text(naver_board_url, params={"code": stock_code, "page": 1})
    except Exception as exc:
        return f"<Naver discussion unavailable: {type(exc).__name__}>"

    nids = parse_naver_discussion_legacy_list(list_html, stock_code=stock_code)
    if not nids:
        return f"<no Naver discussion entries found for {ticker}>"

    details: list[tuple[str, dict[str, str]]] = []
    for nid in nids:
        try:
            detail_html = fetch_text(naver_board_detail_url.format(code=stock_code, nid=nid))
        except Exception:
            continue
        detail = parse_naver_discussion_legacy_detail(
            detail_html,
            normalize_text=normalize_text,
            safe_date=safe_date,
            extract_editor_text=lambda raw_json: _extract_naver_editor_text(
                raw_json,
                normalize_text=normalize_text,
            ),
        )
        if not detail:
            continue
        details.append((nid, detail))
        if len(details) >= limit:
            break

    return render_naver_discussion_legacy_posts(
        ticker,
        stock_code,
        details,
        board_read_url=naver_board_read_url,
        limit=limit,
    )


def fetch_naver_stock_discussion(
    ticker: str,
    *,
    limit: int = 8,
    request_text: Callable[..., Any],
    fetch_text: Callable[..., str],
    stock_code_from_ticker: Callable[[str], str | None],
    normalize_text: Callable[[str], str],
    safe_date: Callable[[str], str],
    naver_discussion_api_url: str,
    naver_board_url: str,
    naver_board_read_url: str,
    naver_board_detail_url: str,
    naver_discussion_detail_url: str,
) -> str:
    stock_code = stock_code_from_ticker(ticker)
    if not stock_code:
        return f"<Naver discussion unavailable: unsupported ticker format {ticker}>"

    try:
        posts = _fetch_naver_stock_discussion_api_posts(
            stock_code,
            limit=limit,
            request_text=request_text,
            naver_discussion_api_url=naver_discussion_api_url,
        )
    except Exception:
        posts = []

    if posts:
        return _render_naver_stock_discussion_posts(
            ticker,
            posts,
            normalize_text=normalize_text,
            safe_date=safe_date,
            naver_discussion_detail_url=naver_discussion_detail_url,
        )

    return _fetch_naver_stock_discussion_legacy(
        ticker,
        limit=limit,
        fetch_text=fetch_text,
        stock_code_from_ticker=stock_code_from_ticker,
        normalize_text=normalize_text,
        safe_date=safe_date,
        naver_board_url=naver_board_url,
        naver_board_read_url=naver_board_read_url,
        naver_board_detail_url=naver_board_detail_url,
    )
