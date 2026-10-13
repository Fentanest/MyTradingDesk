from __future__ import annotations

import json
import re
from typing import Any, Callable
from urllib.parse import parse_qs, urljoin, urlparse


def _extract_naver_mobile_link(href: str, *, naver_mobile_news_url: str) -> str:
    parsed = urlparse(href)
    query = parse_qs(parsed.query)
    office_id = (query.get("office_id") or query.get("officeId") or [""])[0]
    article_id = (query.get("article_id") or query.get("articleId") or [""])[0]
    if office_id and article_id:
        return naver_mobile_news_url.format(office_id=office_id, article_id=article_id)
    return urljoin("https://finance.naver.com", href)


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
    for href, raw_title, raw_office, raw_date in matches:
        title = normalize_text(raw_title)
        office = normalize_text(raw_office)
        date_text = normalize_text(raw_date)
        mobile_link = _extract_naver_mobile_link(href, naver_mobile_news_url=naver_mobile_news_url)
        body = (
            _extract_naver_news_body(
                mobile_link,
                fetch_text=fetch_text,
                normalize_text=normalize_text,
            )
            if count < min(limit, 4)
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


def _extract_naver_editor_text(raw_json: str, *, normalize_text: Callable[[str], str]) -> str:
    try:
        payload = json.loads(raw_json)
    except Exception:
        return normalize_text(raw_json)

    texts: list[str] = []

    def walk(obj: Any) -> None:
        if isinstance(obj, dict):
            value = obj.get("value")
            if isinstance(value, str):
                normalized = normalize_text(value)
                if normalized:
                    texts.append(normalized)
            for child in obj.values():
                walk(child)
        elif isinstance(obj, list):
            for child in obj:
                walk(child)

    walk(payload)
    deduped: list[str] = []
    seen: set[str] = set()
    for text in texts:
        if text in seen:
            continue
        seen.add(text)
        deduped.append(text)
    return "\n".join(deduped[:20]).strip()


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


def _render_naver_stock_discussion_posts(
    ticker: str,
    posts: list[dict[str, Any]],
    *,
    normalize_text: Callable[[str], str],
    safe_date: Callable[[str], str],
    naver_discussion_detail_url: str,
) -> str:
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
        content = _extract_naver_editor_text(raw_content, normalize_text=normalize_text) if raw_content else ""
        lines.append(f"### {title}")
        lines.append(f"- Writer: {writer.get('nickname') or '?'}")
        lines.append(f"- Written at: {safe_date(str(post.get('writtenAt') or ''))}")
        if stock_code and post_id:
            lines.append(f"- Link: {naver_discussion_detail_url.format(code=stock_code, nid=post_id)}")
        if content:
            lines.append(f"- Content excerpt: {content[:900]}")
        lines.append("")

    return "\n".join(lines).strip()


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
            detail_html = fetch_text(naver_board_detail_url.format(code=stock_code, nid=nid))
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
        content = _extract_naver_editor_text(
            discussion.get("contentJsonSwReplaced", ""),
            normalize_text=normalize_text,
        )
        lines.append(f"### {discussion.get('title') or f'Post {nid}'}")
        lines.append(f"- Writer: {writer.get('nickname') or '?'}")
        lines.append(f"- Written at: {safe_date(str(discussion.get('writtenAt') or ''))}")
        lines.append(f"- Link: {naver_board_read_url}?code={stock_code}&nid={nid}&page=1")
        if content:
            lines.append(f"- Content excerpt: {content[:900]}")
        lines.append("")
        count += 1
        if count >= limit:
            break

    if count == 0:
        return f"<no detailed Naver discussion posts could be parsed for {ticker}>"
    return "\n".join(lines).strip()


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
