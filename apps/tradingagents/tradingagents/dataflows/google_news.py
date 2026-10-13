"""Public Google News RSS fetcher for market- and company-specific headlines."""

from __future__ import annotations

from datetime import datetime, timedelta, timezone
from email.utils import parsedate_to_datetime
import html
import logging
import re
from typing import Iterable
from urllib.parse import quote_plus
from urllib.request import Request, urlopen
from xml.etree import ElementTree

logger = logging.getLogger(__name__)

_UA = "tradingagents/0.2 (+https://github.com/TauricResearch/TradingAgents)"


def _strip_html(text: str) -> str:
    return re.sub(r"<[^>]+>", "", html.unescape(text or "")).strip()


def _build_search_url(query: str, hl: str, gl: str, ceid: str, days: int) -> str:
    encoded = quote_plus(f"{query} when:{days}d")
    return (
        "https://news.google.com/rss/search"
        f"?q={encoded}&hl={hl}&gl={gl}&ceid={ceid}"
    )


def fetch_google_news_rss(
    queries: str | Iterable[str],
    *,
    look_back_days: int = 7,
    limit: int = 10,
    hl: str = "en-US",
    gl: str = "US",
    ceid: str = "US:en",
    section_title: str | None = None,
) -> str:
    """Fetch and format Google News RSS items for one or more queries."""
    if isinstance(queries, str):
        query_list = [queries]
    else:
        query_list = [q for q in queries if q]

    if not query_list:
        return "<no Google News queries provided>"

    cutoff = datetime.now(timezone.utc) - timedelta(days=look_back_days)
    items: list[dict] = []
    seen: set[tuple[str, str]] = set()

    for query in query_list:
        url = _build_search_url(query, hl, gl, ceid, look_back_days)
        req = Request(url, headers={"User-Agent": _UA, "Accept": "application/rss+xml"})
        try:
            with urlopen(req, timeout=10.0) as resp:
                payload = resp.read()
        except Exception as exc:
            logger.warning("Google News RSS fetch failed for %s: %s", query, exc)
            continue

        try:
            root = ElementTree.fromstring(payload)
        except ElementTree.ParseError as exc:
            logger.warning("Google News RSS parse failed for %s: %s", query, exc)
            continue

        for item in root.findall(".//item"):
            title = (item.findtext("title") or "").strip()
            link = (item.findtext("link") or "").strip()
            description = _strip_html(item.findtext("description") or "")
            pub_raw = item.findtext("pubDate") or ""
            source_el = item.find("source")
            source = source_el.text.strip() if source_el is not None and source_el.text else "Google News"

            pub_dt = None
            if pub_raw:
                try:
                    pub_dt = parsedate_to_datetime(pub_raw)
                except Exception:
                    pub_dt = None

            if pub_dt is not None and pub_dt < cutoff:
                continue

            key = (title, link)
            if key in seen:
                continue
            seen.add(key)
            items.append(
                {
                    "title": title or "No title",
                    "link": link,
                    "description": description,
                    "source": source,
                    "pub_date": pub_dt,
                }
            )
            if len(items) >= limit:
                break

        if len(items) >= limit:
            break

    if not items:
        return (
            f"<no Google News items found for "
            f"{', '.join(query_list)} in the past {look_back_days} days>"
        )

    if section_title is None:
        end_date = datetime.now(timezone.utc).date().isoformat()
        start_date = (datetime.now(timezone.utc) - timedelta(days=look_back_days)).date().isoformat()
        section_title = f"## Google News, from {start_date} to {end_date}:"

    lines = [section_title, ""]
    for item in items[:limit]:
        pub_str = ""
        if item["pub_date"] is not None:
            pub_str = item["pub_date"].astimezone(timezone.utc).date().isoformat()
        title_line = f"### {item['title']} (source: {item['source']}"
        if pub_str:
            title_line += f", published: {pub_str}"
        title_line += ")"
        lines.append(title_line)
        if item["description"]:
            lines.append(item["description"])
        if item["link"]:
            lines.append(f"Link: {item['link']}")
        lines.append("")

    return "\n".join(lines).strip()
