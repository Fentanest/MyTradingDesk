"""Pure ThinkPool parsing, normalization, and Markdown rendering helpers.

HTTP transport and concurrent fetch orchestration stay in the service
adapters. This module contains the deterministic snapshot, discussion, and
detail parsing shared by context-service and TradingAgents.
"""

from __future__ import annotations

import json
import re
from collections.abc import Callable
from typing import Any

from .kr_web_common import normalize_text, safe_date, truncate_text


def normalize_thinkpool_upjong(
    upjong: dict[str, Any] | None,
    *,
    normalize_text: Callable[[str], str] = normalize_text,
) -> dict[str, str]:
    source = upjong if isinstance(upjong, dict) else {}
    return {
        "type": normalize_text(str(source.get("type") or "")),
        "category_name": normalize_text(str(source.get("ctName") or "")),
        "framing": normalize_text(str(source.get("header") or "")),
    }


def normalize_thinkpool_summary(
    summary: dict[str, Any] | None,
    *,
    normalize_text: Callable[[str], str] = normalize_text,
) -> tuple[str, list[dict[str, Any]]]:
    source = summary if isinstance(summary, dict) else {}
    bold_summary = normalize_text(str((source.get("boldSummary") or {}).get("text") or ""))
    thin_summary = [
        item
        for item in (source.get("thinSummaryList") or [])
        if isinstance(item, dict) and normalize_text(str(item.get("title") or ""))
    ]
    return bold_summary, thin_summary


def normalize_thinkpool_issue_keywords(
    keywords: list[dict[str, Any]] | None,
    *,
    normalize_text: Callable[[str], str] = normalize_text,
) -> list[str]:
    issue_terms = [
        normalize_text(str(item.get("is_str") or ""))
        for item in (keywords or [])
        if isinstance(item, dict) and normalize_text(str(item.get("is_str") or ""))
    ]
    return list(dict.fromkeys(issue_terms))


def normalize_thinkpool_modules(
    modules: list[dict[str, Any]] | None,
    *,
    module_limit: int,
    include_links: bool = False,
    normalize_text: Callable[[str], str] = normalize_text,
    truncate_text: Callable[[str], str] = truncate_text,
) -> list[dict[str, str]]:
    rendered_modules: list[dict[str, str]] = []
    for item in modules or []:
        if not isinstance(item, dict):
            continue
        title = normalize_text(str(item.get("module_title") or item.get("module_name") or ""))
        summary_text = normalize_text(str(item.get("module_summary") or ""))
        detail = truncate_text(str(item.get("module_cnts") or ""), 900)
        if not title and not summary_text and not detail:
            continue
        rendered_modules.append(
            {
                "name": normalize_text(str(item.get("module_name") or "")),
                "title": title,
                "date": normalize_text(str(item.get("module_date") or "")),
                "summary": summary_text,
                "detail": detail,
                "link": normalize_text(str(item.get("module_url") or "")) if include_links else "",
            }
        )
        if len(rendered_modules) >= module_limit:
            break
    return rendered_modules


def format_thinkpool_issue_news_report_snapshot(
    ticker: str,
    *,
    upjong: dict[str, Any] | None = None,
    summary: dict[str, Any] | None = None,
    keywords: list[dict[str, Any]] | None = None,
    modules: list[dict[str, Any]] | None = None,
    errors: list[str] | None = None,
    headline_limit: int = 5,
    module_limit: int = 3,
    keyword_limit: int = 8,
    item_url: str = "",
    include_links: bool = False,
    normalize_text: Callable[[str], str] = normalize_text,
    truncate_text: Callable[[str], str] = truncate_text,
) -> str:
    upjong_source = upjong if isinstance(upjong, dict) else {}
    bold_summary, thin_summary = normalize_thinkpool_summary(summary, normalize_text=normalize_text)
    issue_terms = normalize_thinkpool_issue_keywords(keywords, normalize_text=normalize_text)
    rendered_modules = normalize_thinkpool_modules(
        modules,
        module_limit=module_limit,
        include_links=include_links,
        normalize_text=normalize_text,
        truncate_text=truncate_text,
    )
    fetch_errors = list(errors or [])

    if not any([bold_summary, thin_summary, issue_terms, rendered_modules, upjong_source]):
        details = ", ".join(fetch_errors) if fetch_errors else "no parsable content"
        return f"<ThinkPool snapshot unavailable for {ticker}: {details}>"

    lines = [f"## ThinkPool issue / news / report snapshot for {ticker}", ""]

    upjong_view = normalize_thinkpool_upjong(upjong_source, normalize_text=normalize_text)
    market_type = upjong_view["type"]
    category_name = upjong_view["category_name"]
    framing = upjong_view["framing"]
    if market_type or category_name:
        lines.append(f"- Market context: {' / '.join(part for part in [market_type, category_name] if part)}")
    if framing:
        lines.append(f"- Framing: {framing}")
    if issue_terms:
        lines.append(f"- Key issues: {', '.join(issue_terms[:keyword_limit])}")
    if bold_summary:
        lines.append(f"- ThinkPool summary: {bold_summary}")
    if item_url:
        lines.append(f"- Link: {item_url}")
    if fetch_errors:
        lines.append(f"- Partial fetch warnings: {', '.join(fetch_errors)}")

    if thin_summary:
        lines.append("")
        lines.append("### Recent ThinkPool headlines")
        for item in thin_summary[:headline_limit]:
            title = normalize_text(str(item.get("title") or ""))
            if not title:
                continue
            date_text = normalize_text(str(item.get("wDate") or ""))
            prefix = f"[{date_text}] " if date_text else ""
            if include_links:
                headline_link = normalize_text(
                    str(
                        item.get("url")
                        or item.get("link")
                        or item.get("href")
                        or item.get("item_url")
                        or item_url
                    )
                )
                lines.append(f"### {prefix}{title}")
                lines.append(f"- Link: {headline_link}")
            else:
                lines.append(f"- {prefix}{title}")

    if rendered_modules:
        lines.append("")
        lines.append("### ThinkPool analysis modules")
        for item in rendered_modules:
            title = item["title"] or item["name"] or "ThinkPool module"
            lines.append(f"### {title}")
            if item["name"] and item["name"] != title:
                lines.append(f"- Module: {item['name']}")
            if item["date"]:
                lines.append(f"- Published: {item['date']}")
            if include_links and item["link"]:
                lines.append(f"- Link: {item['link']}")
            if item["summary"]:
                lines.append(f"- Summary: {item['summary']}")
            if item["detail"]:
                lines.append(f"- Detail excerpt: {item['detail']}")
            lines.append("")

    return "\n".join(lines).strip()


def parse_thinkpool_discussion_list(
    html_text: str,
    *,
    normalize_text: Callable[[str], str] = normalize_text,
) -> list[dict[str, str]]:
    blocks = re.findall(r'(?is)<div class="post">(.*?)</div>\s*</div>', html_text)
    entries: list[dict[str, str]] = []
    for block in blocks:
        link_match = re.search(r"/stockDiscuss/([0-9]{6})/cont/([0-9]+)", block)
        title_match = re.search(r'(?is)<span class="obj">(.*?)</span>', block)
        nick_match = re.search(r'(?is)<span class="nickname[^"]*">(.*?)</span>', block)
        date_match = re.search(r'(?is)<span class="date[^"]*">(.*?)</span>', block)
        views_match = re.search(r"조회\s*<em>([^<]+)</em>", block)
        votes_match = re.search(r"추/반\s*<em>([^<]+)/([^<]+)</em>", block)
        comments_match = re.search(r'(?is)<span class="recount">\[(\d+)\]</span>', block)
        if not link_match or not title_match:
            continue
        entries.append(
            {
                "code": link_match.group(1),
                "sn": link_match.group(2),
                "title": normalize_text(title_match.group(1)),
                "writer": normalize_text(nick_match.group(1) if nick_match else ""),
                "date": normalize_text(date_match.group(1) if date_match else ""),
                "views": normalize_text(views_match.group(1) if views_match else ""),
                "recommends": normalize_text(votes_match.group(1) if votes_match else ""),
                "opposes": normalize_text(votes_match.group(2) if votes_match else ""),
                "comments": normalize_text(comments_match.group(1) if comments_match else ""),
            }
        )
    return entries


def parse_thinkpool_discussion_detail(
    html_text: str,
    *,
    truncate_text: Callable[[str], str] = truncate_text,
    safe_date: Callable[[str], str] = safe_date,
) -> dict[str, str]:
    content_match = re.search(
        r'(?is)<div class="viewContent">\s*<div>(.*?)</div>\s*<div class="board-top-btn">',
        html_text,
    )
    regdate_match = re.search(r'regdate:"([^"]+)"', html_text)
    regdate_raw = regdate_match.group(1) if regdate_match else ""
    if regdate_raw:
        try:
            regdate_raw = json.loads(f'"{regdate_raw}"')
        except Exception:
            pass
    content = content_match.group(1) if content_match else ""
    # Discard non-post markup before the shared tag stripper exposes its text.
    content = re.sub(r"<(style|script)\b[^>]*>.*?</\1\s*>", " ", content, flags=re.I | re.S)
    return {
        "content": truncate_text(content, 1200),
        "regdate": safe_date(regdate_raw),
    }


def format_thinkpool_stock_discussion(
    ticker: str,
    entries: list[dict[str, str]],
    *,
    details: list[dict[str, str]] | None = None,
    detail_url_template: str,
    limit: int = 6,
) -> str:
    lines = [f"## ThinkPool stock discussion for {ticker}", ""]
    rendered = 0
    for index, entry in enumerate(entries):
        detail = details[index] if details and index < len(details) else {}
        title = entry["title"] or f"Post {entry['sn']}"
        lines.append(f"### {title}")
        if entry["writer"]:
            lines.append(f"- Writer: {entry['writer']}")
        written_at = detail.get("regdate") or entry["date"]
        if written_at:
            lines.append(f"- Written at: {written_at}")
        lines.append(
            "- Views / Recs / Opposes / Comments: "
            f"{entry['views'] or '?'} / {entry['recommends'] or '?'} / {entry['opposes'] or '?'} / {entry['comments'] or '0'}"
        )
        lines.append(
            f"- Link: {detail_url_template.format(code=entry['code'], sn=entry['sn'])}"
        )
        if detail.get("content"):
            lines.append(f"- Content excerpt: {detail['content']}")
        lines.append("")
        rendered += 1
        if rendered >= limit:
            break

    return "\n".join(lines).strip()


__all__ = [
    "format_thinkpool_issue_news_report_snapshot",
    "format_thinkpool_stock_discussion",
    "normalize_thinkpool_issue_keywords",
    "normalize_thinkpool_modules",
    "normalize_thinkpool_summary",
    "normalize_thinkpool_upjong",
    "parse_thinkpool_discussion_detail",
    "parse_thinkpool_discussion_list",
]
