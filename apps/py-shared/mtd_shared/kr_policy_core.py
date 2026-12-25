"""Pure Korean policy feed RSS/HTML/ECOS parsing and formatting helpers.

Network reads, API keys, and concurrent source orchestration stay in the
context-service and TradingAgents policy adapters. This module handles only
deterministic XML/JSON parsing and Markdown rendering.
"""

from __future__ import annotations

import re
from collections.abc import Callable, Iterable
from typing import Any
from urllib.parse import urljoin
from xml.etree import ElementTree

from .kr_web_common import normalize_text

MINISTRY_FEED_HEADINGS = {
    "MOFE": "## Ministry of Economy and Finance official feed",
    "MOTIE": "## Ministry of Trade, Industry and Energy official feed",
}


def parse_ministry_rss_items(
    root: ElementTree.Element | str | bytes,
    *,
    limit: int | None = None,
) -> list[dict[str, str]]:
    if isinstance(root, str):
        root = ElementTree.fromstring(root.encode("utf-8"))
    elif isinstance(root, bytes):
        root = ElementTree.fromstring(root)
    items = root.findall(".//item")
    if limit is not None:
        items = items[:limit]
    return [
        {
            "title": item.findtext("title", default="No title"),
            "published": item.findtext("pubDate", default="?"),
            "author": item.findtext("author", default="?"),
            "link": item.findtext("link", default=""),
        }
        for item in items
    ]


def format_ministry_press_releases(
    items: list[dict[str, str]],
    *,
    ministry: str,
    limit: int = 5,
) -> str:
    heading = MINISTRY_FEED_HEADINGS[ministry]
    if not items:
        return f"<{ministry} official feed returned no items>"
    lines = [heading, ""]
    for item in items[:limit]:
        lines.append(f"### {item.get('title', 'No title')}")
        lines.append(f"- Published: {item.get('published', '?')}")
        lines.append(f"- Author: {item.get('author', '?')}")
        lines.append(f"- Link: {item.get('link', '')}")
        lines.append("")
    return "\n".join(lines).strip()


def parse_bok_monetary_policy_items(
    html_text: str,
    *,
    normalize_text: Callable[[str], str] = normalize_text,
) -> list[dict[str, str]]:
    matches = re.findall(
        r"<a href='(/portal/bbs/B0000169/view\.do\?[^']+)'[^>]*class=\"i-goView\">(.*?)</a>",
        html_text,
        flags=re.S,
    )
    seen: set[str] = set()
    items: list[dict[str, str]] = []
    for href, raw_title in matches:
        title = normalize_text(raw_title)
        if title in seen:
            continue
        seen.add(title)
        items.append(
            {
                "title": title,
                "link": urljoin("https://www.bok.or.kr", href.replace("&amp;", "&")),
            }
        )
    return items


def format_bok_monetary_policy_updates(
    items: list[dict[str, str]],
    *,
    limit: int = 5,
) -> str:
    if not items:
        return "<Bank of Korea official feed returned no parsed items>"
    lines = ["## Bank of Korea official monetary-policy feed", ""]
    for item in items[:limit]:
        lines.append(f"### {item.get('title') or ''}")
        lines.append(f"- Link: {item.get('link') or ''}")
        lines.append("")
    return "\n".join(lines).strip()


def parse_bok_ecos_statistics(
    payload: Any,
    *,
    limit: int | None = None,
) -> list[dict[str, Any]]:
    rows = ((payload or {}).get("KeyStatisticList") or {}).get("row") or []
    if not isinstance(rows, list):
        return []
    normalized = [row for row in rows if isinstance(row, dict)]
    if limit is not None:
        normalized = normalized[:limit]
    return normalized


def format_bok_ecos_key_statistics(
    rows: list[dict[str, Any]],
    *,
    limit: int = 12,
) -> str:
    if not rows:
        return "<BOK ECOS returned no key statistics>"
    lines = ["## Bank of Korea ECOS key statistics", ""]
    for row in rows[:limit]:
        lines.append(
            f"- {row.get('CLASS_NAME')} | {row.get('KEYSTAT_NAME')}: "
            f"{row.get('DATA_VALUE')} {row.get('UNIT_NAME')} "
            f"(cycle: {row.get('CYCLE')})"
        )
    return "\n".join(lines).strip()


def format_korean_policy_feeds(sections: Iterable[str]) -> str:
    parts = [
        str(section).strip()
        for section in sections
        if str(section or "").strip()
    ]
    return "\n\n".join(parts).strip()


__all__ = [
    "MINISTRY_FEED_HEADINGS",
    "format_bok_ecos_key_statistics",
    "format_bok_monetary_policy_updates",
    "format_korean_policy_feeds",
    "format_ministry_press_releases",
    "parse_bok_ecos_statistics",
    "parse_bok_monetary_policy_items",
    "parse_ministry_rss_items",
]
