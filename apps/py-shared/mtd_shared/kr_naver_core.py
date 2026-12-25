"""Pure Naver finance news and stock-discussion helpers.

Both services keep HTTP transport and request orchestration in their local
adapters; this module only parses payloads and renders the shared Markdown.
"""

from __future__ import annotations

import json
import re
from collections.abc import Callable
from typing import Any

from .kr_web_common import (
    NAVER_MOBILE_NEWS_URL,
    extract_naver_editor_text,
    extract_naver_mobile_link,
    normalize_text,
    safe_date,
)

NAVER_DISCUSSION_DETAIL_URL = "https://stock.naver.com/domestic/stock/{code}/discussion/{nid}"


def find_naver_discussion_payload(obj: Any) -> dict[str, Any] | None:
    if isinstance(obj, dict):
        keys = {"title", "writtenAt", "writer", "contentJsonSwReplaced"}
        if keys.issubset(obj.keys()):
            return obj
        for value in obj.values():
            found = find_naver_discussion_payload(value)
            if found:
                return found
    elif isinstance(obj, list):
        for value in obj:
            found = find_naver_discussion_payload(value)
            if found:
                return found
    return None


def naver_discussion_api_headers(stock_code: str) -> dict[str, str]:
    return {
        "Accept": "application/json, text/plain, */*",
        "Referer": f"https://stock.naver.com/domestic/stock/{stock_code}/discussion?chip=all",
    }


def naver_discussion_api_params(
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


def extract_naver_discussion_api_posts(
    payload: Any,
    *,
    stock_code: str,
    seen_ids: set[str] | None = None,
    limit: int | None = None,
) -> list[dict[str, Any]]:
    batch = payload.get("posts") if isinstance(payload, dict) else None
    if not isinstance(batch, list) or not batch:
        return []
    ids = seen_ids if seen_ids is not None else set()
    posts: list[dict[str, Any]] = []
    for post in batch:
        if not isinstance(post, dict):
            continue
        if str(post.get("itemCode") or "").strip() != stock_code:
            continue
        post_id = str(post.get("id") or "").strip()
        if not post_id or post_id in ids:
            continue
        ids.add(post_id)
        posts.append(post)
        if limit is not None and len(posts) >= limit:
            break
    return posts


def next_naver_discussion_offset(payload: Any, last_offset: str | None) -> str | None:
    if not isinstance(payload, dict):
        return None
    next_offset = str(payload.get("lastOffset") or "").strip()
    if not next_offset or next_offset == last_offset:
        return None
    return next_offset


def render_naver_stock_discussion_posts(
    ticker: str,
    posts: list[dict[str, Any]],
    *,
    normalize_text: Callable[[str], str] = normalize_text,
    safe_date: Callable[[str], str] = safe_date,
    extract_editor_text: Callable[[str], str] = extract_naver_editor_text,
    detail_url_template: str = NAVER_DISCUSSION_DETAIL_URL,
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
        content = extract_editor_text(raw_content) if raw_content else ""
        lines.append(f"### {title}")
        lines.append(f"- Writer: {writer.get('nickname') or '?'}")
        lines.append(f"- Written at: {safe_date(str(post.get('writtenAt') or ''))}")
        if stock_code and post_id:
            lines.append(f"- Link: {detail_url_template.format(code=stock_code, nid=post_id)}")
        if content:
            lines.append(f"- Content excerpt: {content[:900]}")
        lines.append("")

    return "\n".join(lines).strip()


def parse_naver_discussion_legacy_list(list_html: str, *, stock_code: str) -> list[str]:
    entries = re.findall(
        r'href="/item/board_read\.naver\?code=' + re.escape(stock_code) + r'&nid=(\d+)&page=\d+"[^>]*>(.*?)</a>',
        list_html,
        flags=re.S,
    )
    seen_nids: set[str] = set()
    nids: list[str] = []
    for nid, _ in entries:
        if nid in seen_nids:
            continue
        seen_nids.add(nid)
        nids.append(nid)
    return nids


def parse_naver_discussion_legacy_detail(
    detail_html: str,
    *,
    normalize_text: Callable[[str], str] = normalize_text,
    safe_date: Callable[[str], str] = safe_date,
    extract_editor_text: Callable[[str], str] = extract_naver_editor_text,
) -> dict[str, str] | None:
    del normalize_text
    match = re.search(
        r'<script id="__NEXT_DATA__" type="application/json">(.*?)</script>',
        detail_html,
        flags=re.S,
    )
    if not match:
        return None
    try:
        payload = json.loads(match.group(1))
    except Exception:
        return None
    discussion = find_naver_discussion_payload(payload)
    if not discussion:
        return None
    writer = discussion.get("writer") or {}
    content = extract_editor_text(str(discussion.get("contentJsonSwReplaced", "")))
    return {
        "title": str(discussion.get("title") or ""),
        "writer": str(writer.get("nickname") or "?"),
        "written_at": safe_date(str(discussion.get("writtenAt") or "")),
        "content": content,
    }


def render_naver_discussion_legacy_posts(
    ticker: str,
    stock_code: str,
    details: list[tuple[str, dict[str, str]]],
    *,
    board_read_url: str,
    limit: int = 8,
) -> str:
    lines = [f"## Naver stock discussion for {ticker}", ""]
    count = 0
    for nid, detail in details:
        if count >= limit:
            break
        lines.append(f"### {detail.get('title') or f'Post {nid}'}")
        lines.append(f"- Writer: {detail.get('writer') or '?'}")
        lines.append(f"- Written at: {detail.get('written_at') or ''}")
        lines.append(f"- Link: {board_read_url}?code={stock_code}&nid={nid}&page=1")
        content = detail.get("content") or ""
        if content:
            lines.append(f"- Content excerpt: {content[:900]}")
        lines.append("")
        count += 1

    if count == 0:
        return f"<no detailed Naver discussion posts could be parsed for {ticker}>"
    return "\n".join(lines).strip()


def parse_naver_finance_company_news_html(
    html_text: str,
    *,
    naver_mobile_news_url: str = NAVER_MOBILE_NEWS_URL,
    normalize_text: Callable[[str], str] = normalize_text,
) -> list[dict[str, str]]:
    matches = re.findall(
        r'<td class="title">.*?<a href="([^"]*(?:news_read|newsRead)\.naver\?[^"]+)"[^>]*>(.*?)</a>.*?</td>\s*'
        r'<td class="info">(.*?)</td>\s*<td class="date">(.*?)</td>',
        html_text,
        flags=re.S,
    )
    entries: list[dict[str, str]] = []
    for href, raw_title, raw_office, raw_date in matches:
        entries.append(
            {
                "title": normalize_text(raw_title),
                "office": normalize_text(raw_office),
                "published": normalize_text(raw_date),
                "link": extract_naver_mobile_link(
                    href,
                    naver_mobile_news_url=naver_mobile_news_url,
                ),
            }
        )
    return entries


def extract_naver_finance_article_body(
    html_text: str,
    *,
    normalize_text: Callable[[str], str] = normalize_text,
) -> str | None:
    match = re.search(r'<article id="dic_area"[^>]*>(.*?)</article>', html_text, flags=re.S)
    if not match:
        return None
    return normalize_text(match.group(1))


def parse_naver_finance_company_news_api(
    payload: Any,
    *,
    limit: int = 8,
    normalize_text: Callable[[str], str] = normalize_text,
) -> list[dict[str, str]]:
    if not isinstance(payload, dict):
        return []
    entries: list[dict[str, str]] = []
    for cluster in payload.get("clusters", []):
        if not isinstance(cluster, dict):
            continue
        # The public page groups reports of the same event. Keep its leading
        # article, rather than spending the entire limit on one news cluster.
        items = cluster.get("items") or []
        if not items:
            continue
        item = items[0]
        if not isinstance(item, dict):
            continue
        title = normalize_text(str(item.get("title") or ""))
        office_id = str(item.get("officeId") or "")
        article_id = str(item.get("articleId") or "")
        if not title or not office_id.isdigit() or not article_id.isdigit():
            continue
        link = f"https://n.news.naver.com/mnews/article/{office_id}/{article_id}"
        published = str(item.get("datetime") or "")
        if re.fullmatch(r"\d{12}", published):
            published = f"{published[:4]}-{published[4:6]}-{published[6:8]} {published[8:10]}:{published[10:12]}"
        entries.append(
            {
                "title": title,
                "office": normalize_text(str(item.get("officeName") or "Naver 금융")),
                "published": published,
                "link": link,
                "body": normalize_text(str(item.get("body") or "")),
            }
        )
        if len(entries) >= limit:
            break
    return entries


def format_naver_company_news(
    ticker: str,
    entries: list[dict[str, str]],
    *,
    body_limit: int = 4,
) -> str:
    lines = [f"## Korean domestic media coverage for {ticker}", ""]
    count = 0
    for entry in entries:
        lines.extend(
            [
                f"### {entry.get('title') or ''}",
                f"- Source: {entry.get('office') or ''}",
                f"- Published: {entry.get('published') or ''}",
                f"- Link: {entry.get('link') or ''}",
            ]
        )
        body = entry.get("body") or ""
        if count < body_limit and body:
            lines.append(f"- Body excerpt: {body[:900]}")
        lines.append("")
        count += 1
    return "\n".join(lines).strip() if count else ""


__all__ = [
    "NAVER_DISCUSSION_DETAIL_URL",
    "extract_naver_discussion_api_posts",
    "extract_naver_finance_article_body",
    "find_naver_discussion_payload",
    "format_naver_company_news",
    "naver_discussion_api_headers",
    "naver_discussion_api_params",
    "next_naver_discussion_offset",
    "parse_naver_discussion_legacy_detail",
    "parse_naver_discussion_legacy_list",
    "parse_naver_finance_company_news_api",
    "parse_naver_finance_company_news_html",
    "render_naver_discussion_legacy_posts",
    "render_naver_stock_discussion_posts",
]
