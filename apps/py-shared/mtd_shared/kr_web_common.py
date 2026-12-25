"""Pure text, ticker, date, and Naver URL/editor helpers.

Shared by context-service and TradingAgents Korean web adapters. Network
transport and credential handling stay in the service adapters; this module
only performs deterministic parsing and normalization.
"""

from __future__ import annotations

import html
import json
import re
from collections.abc import Callable
from datetime import datetime
from typing import Any
from urllib.parse import parse_qs, urljoin, urlparse

NAVER_MOBILE_NEWS_URL = "https://n.news.naver.com/mnews/article/{office_id}/{article_id}"


def normalize_text(value: str) -> str:
    cleaned = re.sub(r"<br\s*/?>", "\n", value, flags=re.I)
    cleaned = re.sub(r"<[^>]+>", " ", cleaned)
    cleaned = html.unescape(cleaned)
    cleaned = re.sub(r"[ \t\r\f\v]+", " ", cleaned)
    cleaned = re.sub(r"\n{3,}", "\n\n", cleaned)
    return cleaned.strip()


def truncate_text(value: str, limit: int = 900) -> str:
    text = normalize_text(value)
    if len(text) <= limit:
        return text
    return text[: max(limit - 3, 0)].rstrip() + "..."


def stock_code_from_ticker(ticker: str) -> str | None:
    base = (ticker or "").strip().upper().split(".", 1)[0]
    return base if len(base) == 6 and base.isdigit() else None


def safe_date(raw: str) -> str:
    text = (raw or "").strip()
    try:
        return datetime.fromisoformat(text.replace("Z", "+00:00")).strftime("%Y-%m-%d %H:%M")
    except Exception:
        pass
    for fmt in (
        "%Y.%m.%d %H:%M",
        "%Y.%m.%d %H:%M:%S",
        "%Y/%m/%d %H:%M",
        "%Y/%m/%d %H:%M:%S",
        "%Y-%m-%d",
        "%Y-%m-%d %H:%M:%S",
        "%Y-%m-%dT%H:%M:%S",
    ):
        try:
            return datetime.strptime(text, fmt).strftime("%Y-%m-%d %H:%M")
        except Exception:
            continue
    return text


def extract_naver_mobile_link(
    href: str,
    *,
    naver_mobile_news_url: str = NAVER_MOBILE_NEWS_URL,
) -> str:
    parsed = urlparse(href)
    query = parse_qs(parsed.query)
    office_id = (query.get("office_id") or query.get("officeId") or [""])[0]
    article_id = (query.get("article_id") or query.get("articleId") or [""])[0]
    if office_id and article_id:
        return naver_mobile_news_url.format(office_id=office_id, article_id=article_id)
    return urljoin("https://finance.naver.com", href)


def extract_naver_editor_text(
    raw_json: str,
    *,
    normalize_text: Callable[[str], str] = normalize_text,
) -> str:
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


__all__ = [
    "NAVER_MOBILE_NEWS_URL",
    "extract_naver_editor_text",
    "extract_naver_mobile_link",
    "normalize_text",
    "safe_date",
    "stock_code_from_ticker",
    "truncate_text",
]
