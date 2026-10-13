from __future__ import annotations

import json
import re
import time
from typing import Any

from .kr_web_common import (
    extract_naver_editor_text,
    extract_naver_mobile_link,
    fetch_text,
    normalize_text,
    request_text,
    safe_date,
    stock_code_from_ticker,
)


NAVER_DISCUSSION_API_URL = "https://stock.naver.com/api/community/discussion/posts"
NAVER_BOARD_URL = "https://finance.naver.com/item/board.naver"
NAVER_BOARD_READ_URL = "https://finance.naver.com/item/board_read.naver"
NAVER_BOARD_DETAIL_URL = "https://m.stock.naver.com/pc/domestic/stock/{code}/discussion/{nid}"
NAVER_DISCUSSION_DETAIL_URL = "https://stock.naver.com/domestic/stock/{code}/discussion/{nid}"
NAVER_FINANCE_NEWS_IFRAME_URL = "https://finance.naver.com/item/news_news.naver"
NAVER_NEWS_BODY_TOTAL_BUDGET_SECONDS = 5.0


def _extract_naver_news_body(url: str, *, timeout: float = 4) -> str:
    try:
        text = fetch_text(url, timeout=timeout)
    except Exception as exc:
        return f"<domestic article body unavailable: {type(exc).__name__}>"
    match = re.search(r'<article id="dic_area"[^>]*>(.*?)</article>', text, flags=re.S)
    if not match:
        return "<domestic article body unavailable: article block missing>"
    body = normalize_text(match.group(1))
    return body[:900] if body else "<domestic article body unavailable: empty article>"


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

    try:
        text = fetch_text(
            NAVER_FINANCE_NEWS_IFRAME_URL,
            params={"code": stock_code, "page": "", "clusterId": ""},
            headers={"Referer": f"https://finance.naver.com/item/news.naver?code={stock_code}"},
            timeout=list_timeout_seconds,
        )
    except Exception as exc:
        return f"<domestic media unavailable: {type(exc).__name__}>"

    matches = re.findall(
        r'<td class="title">.*?<a href="([^"]*(?:news_read|newsRead)\.naver\?[^"]+)"[^>]*>(.*?)</a>.*?</td>\s*'
        r'<td class="info">(.*?)</td>\s*<td class="date">(.*?)</td>',
        text,
        flags=re.S,
    )
    if not matches:
        return f"<no domestic media items found for {ticker}>"

    lines = [f"## Korean domestic media coverage for {ticker}", ""]
    count = 0
    body_limit = 4 if body_fetch_limit is None else max(0, body_fetch_limit)
    started_at = time.monotonic()
    for href, raw_title, raw_office, raw_date in matches:
        title = normalize_text(raw_title)
        office = normalize_text(raw_office)
        date_text = normalize_text(raw_date)
        mobile_link = extract_naver_mobile_link(href)
        remaining_budget = NAVER_NEWS_BODY_TOTAL_BUDGET_SECONDS - (time.monotonic() - started_at)
        body = (
            _extract_naver_news_body(mobile_link, timeout=min(4.0, max(0.5, remaining_budget)))
            if count < min(limit, body_limit) and remaining_budget > 0
            else ""
        )
        lines.append(f"### {title}")
        lines.append(f"- Source: {office}")
        lines.append(f"- Published: {date_text}")
        lines.append(f"- Link: {mobile_link}")
        if body:
            lines.append(f"- Body excerpt: {body}")
        lines.append("")
        count += 1
        if count >= limit:
            break
    return "\n".join(lines).strip()


def _find_naver_discussion_payload(obj: Any) -> dict[str, Any] | None:
    if isinstance(obj, dict):
        keys = {"title", "writtenAt", "writer", "contentJsonSwReplaced"}
        if keys.issubset(obj.keys()):
            return obj
        for value in obj.values():
            found = _find_naver_discussion_payload(value)
            if found:
                return found
    elif isinstance(obj, list):
        for value in obj:
            found = _find_naver_discussion_payload(value)
            if found:
                return found
    return None


def _naver_discussion_api_headers(stock_code: str) -> dict[str, str]:
    return {
        "Accept": "application/json, text/plain, */*",
        "Referer": f"https://stock.naver.com/domestic/stock/{stock_code}/discussion?chip=all",
    }


def _naver_discussion_api_params(
    stock_code: str,
    *,
    page_size: int,
    last_offset: str | None = None,
) -> dict[str, str]:
    params = {
        "itemCode": stock_code,
        "discussionType": "domesticStock",
        "isHolderOnly": "false",
        "excludesItemNews": "true",
        "isItemNewsOnly": "false",
        "isCleanbotPassedOnly": "false",
        "pageSize": str(page_size),
    }
    if last_offset:
        params["lastOffset"] = str(last_offset)
    return params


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

        for post in batch:
            if not isinstance(post, dict):
                continue
            if str(post.get("itemCode") or "").strip() != stock_code:
                continue
            post_id = str(post.get("id") or "").strip()
            if not post_id or post_id in seen_ids:
                continue
            seen_ids.add(post_id)
            posts.append(post)
            if len(posts) >= limit:
                return posts

        next_offset = str(payload.get("lastOffset") or "").strip()
        if not next_offset or next_offset == last_offset:
            break
        last_offset = next_offset

    return posts


def _render_naver_stock_discussion_posts(ticker: str, posts: list[dict[str, Any]]) -> str:
    lines = [f"## Naver stock discussion for {ticker}", ""]

    for post in posts:
        post_id = str(post.get("id") or "").strip()
        stock_code = str(post.get("itemCode") or "").strip()
        writer = post.get("writer") or {}
        title = normalize_text(str(post.get("title") or f"Post {post_id}"))
        raw_content = (
            str(post.get("contentJsonSwReplaced") or "").strip()
            or str(post.get("contentSwReplacedButImg") or "").strip()
            or str(post.get("contentSwReplaced") or "").strip()
        )
        content = extract_naver_editor_text(raw_content) if raw_content else ""
        lines.append(f"### {title}")
        lines.append(f"- Writer: {writer.get('nickname') or '?'}")
        lines.append(f"- Written at: {safe_date(str(post.get('writtenAt') or ''))}")
        if stock_code and post_id:
            lines.append(f"- Link: {NAVER_DISCUSSION_DETAIL_URL.format(code=stock_code, nid=post_id)}")
        if content:
            lines.append(f"- Content excerpt: {content[:900]}")
        lines.append("")

    return "\n".join(lines).strip()


def _fetch_naver_stock_discussion_legacy(ticker: str, *, limit: int = 8) -> str:
    stock_code = stock_code_from_ticker(ticker)
    if not stock_code:
        return f"<Naver discussion unavailable: unsupported ticker format {ticker}>"

    try:
        list_html = fetch_text(NAVER_BOARD_URL, params={"code": stock_code, "page": 1}, timeout=6)
    except Exception as exc:
        return f"<Naver discussion unavailable: {type(exc).__name__}>"

    entries = re.findall(
        r'href="/item/board_read\.naver\?code=' + re.escape(stock_code) + r'&nid=(\d+)&page=\d+"[^>]*>(.*?)</a>',
        list_html,
        flags=re.S,
    )
    if not entries:
        return f"<no Naver discussion entries found for {ticker}>"

    lines = [f"## Naver stock discussion for {ticker}", ""]
    seen_nids: set[str] = set()
    count = 0
    for nid, _ in entries:
        if nid in seen_nids:
            continue
        seen_nids.add(nid)
        try:
            detail_html = fetch_text(NAVER_BOARD_DETAIL_URL.format(code=stock_code, nid=nid), timeout=4)
        except Exception:
            continue
        match = re.search(
            r'<script id="__NEXT_DATA__" type="application/json">(.*?)</script>',
            detail_html,
            flags=re.S,
        )
        if not match:
            continue
        try:
            payload = json.loads(match.group(1))
        except Exception:
            continue
        discussion = _find_naver_discussion_payload(payload)
        if not discussion:
            continue
        writer = discussion.get("writer") or {}
        content = extract_naver_editor_text(discussion.get("contentJsonSwReplaced", ""))
        lines.append(f"### {discussion.get('title') or f'Post {nid}'}")
        lines.append(f"- Writer: {writer.get('nickname') or '?'}")
        lines.append(f"- Written at: {safe_date(str(discussion.get('writtenAt') or ''))}")
        lines.append(f"- Link: {NAVER_BOARD_READ_URL}?code={stock_code}&nid={nid}&page=1")
        if content:
            lines.append(f"- Content excerpt: {content[:900]}")
        lines.append("")
        count += 1
        if count >= limit:
            break

    if count == 0:
        return f"<no detailed Naver discussion posts could be parsed for {ticker}>"
    return "\n".join(lines).strip()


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
