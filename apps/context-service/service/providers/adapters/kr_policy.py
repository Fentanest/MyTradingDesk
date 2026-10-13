from __future__ import annotations

from concurrent.futures import ThreadPoolExecutor
import os
import re
from typing import Any
from urllib.parse import urljoin
from xml.etree import ElementTree

import requests

from .kr_web_common import DEFAULT_HEADERS, fetch_text, safe_date


MOFE_PRESS_RSS_URLS = (
    "https://www.mofe.go.kr/com/detailRssTagService.do?bbsId=MOSFBBS_000000000028",
    "https://mofe.go.kr/com/detailRssTagService.do?bbsId=MOSFBBS_000000000028",
)
MOTIE_PRESS_RSS_URLS = (
    "https://www.motie.go.kr/kor/article/ATCL3f49a5a8c/rss",
    "http://www.motie.go.kr/kor/article/ATCL3f49a5a8c/rss",
)
BOK_POLICY_PAGE_URL = "https://www.bok.or.kr/portal/singl/crncyPolicyDrcMtg/listYear.do?mtgSe=A&menuNo=200755"
BOK_ECOS_BASE_URL = "https://ecos.bok.or.kr/api"
BOK_ECOS_API_KEY_ENV = "BOK_ECOS_API_KEY"
POLICY_FEED_SOURCE_TIMEOUT_SECONDS = 4.5


def _bok_ecos_api_key() -> str | None:
    key = os.getenv(BOK_ECOS_API_KEY_ENV, "").strip()
    return key or None


def _fetch_xml_root(
    url: str,
    *,
    method: str = "GET",
    data: dict[str, Any] | None = None,
    verify: bool = True,
    timeout: float = POLICY_FEED_SOURCE_TIMEOUT_SECONDS,
) -> ElementTree.Element:
    text = fetch_text(url, method=method, data=data, verify=verify, timeout=timeout)
    return ElementTree.fromstring(text.encode("utf-8"))


def fetch_mofe_press_releases(
    *,
    limit: int = 5,
    timeout_seconds: float = POLICY_FEED_SOURCE_TIMEOUT_SECONDS,
    allow_secondary_urls: bool = True,
) -> str:
    root = None
    last_exc: Exception | None = None
    urls = MOFE_PRESS_RSS_URLS if allow_secondary_urls else MOFE_PRESS_RSS_URLS[:1]
    for url in urls:
        try:
            root = _fetch_xml_root(url, verify=False, timeout=timeout_seconds)
            break
        except Exception as exc:
            last_exc = exc
    if root is None:
        return f"<MOFE official feed unavailable: {type(last_exc).__name__ if last_exc else 'UnknownError'}>"

    items = root.findall(".//item")
    if not items:
        return "<MOFE official feed returned no items>"

    lines = ["## Ministry of Economy and Finance official feed", ""]
    for item in items[:limit]:
        lines.append(f"### {item.findtext('title', default='No title')}")
        lines.append(f"- Published: {item.findtext('pubDate', default='?')}")
        lines.append(f"- Author: {item.findtext('author', default='?')}")
        lines.append(f"- Link: {item.findtext('link', default='')}")
        lines.append("")
    return "\n".join(lines).strip()


def fetch_motie_press_releases(
    *,
    limit: int = 5,
    timeout_seconds: float = POLICY_FEED_SOURCE_TIMEOUT_SECONDS,
    allow_secondary_urls: bool = True,
) -> str:
    root = None
    last_exc: Exception | None = None
    urls = MOTIE_PRESS_RSS_URLS if allow_secondary_urls else MOTIE_PRESS_RSS_URLS[:1]
    for url in urls:
        try:
            root = _fetch_xml_root(url, method="POST", verify=False, timeout=timeout_seconds)
            break
        except Exception as exc:
            last_exc = exc
    if root is None:
        return f"<MOTIE official feed unavailable: {type(last_exc).__name__ if last_exc else 'UnknownError'}>"

    items = root.findall(".//item")
    if not items:
        return "<MOTIE official feed returned no items>"

    lines = ["## Ministry of Trade, Industry and Energy official feed", ""]
    for item in items[:limit]:
        lines.append(f"### {item.findtext('title', default='No title')}")
        lines.append(f"- Published: {item.findtext('pubDate', default='?')}")
        lines.append(f"- Author: {item.findtext('author', default='?')}")
        lines.append(f"- Link: {item.findtext('link', default='')}")
        lines.append("")
    return "\n".join(lines).strip()


def fetch_bok_monetary_policy_updates(*, limit: int = 5, timeout_seconds: float = POLICY_FEED_SOURCE_TIMEOUT_SECONDS) -> str:
    try:
        html_text = fetch_text(BOK_POLICY_PAGE_URL, timeout=timeout_seconds)
    except Exception as exc:
        return f"<Bank of Korea official feed unavailable: {type(exc).__name__}>"

    matches = re.findall(
        r"<a href='(/portal/bbs/B0000169/view\.do\?[^']+)'[^>]*class=\"i-goView\">(.*?)</a>",
        html_text,
        flags=re.S,
    )
    if not matches:
        return "<Bank of Korea official feed returned no parsed items>"

    lines = ["## Bank of Korea official monetary-policy feed", ""]
    seen: set[str] = set()
    for href, raw_title in matches:
        title = " ".join(str(raw_title).split())
        if title in seen:
            continue
        seen.add(title)
        lines.append(f"### {title}")
        lines.append(f"- Link: {urljoin('https://www.bok.or.kr', href.replace('&amp;', '&'))}")
        lines.append("")
        if len(seen) >= limit:
            break
    return "\n".join(lines).strip()


def fetch_bok_ecos_key_statistics(*, limit: int = 12, timeout_seconds: float = POLICY_FEED_SOURCE_TIMEOUT_SECONDS) -> str:
    api_key = _bok_ecos_api_key()
    if not api_key:
        return f"<BOK ECOS unavailable: {BOK_ECOS_API_KEY_ENV} not set>"

    try:
        payload = requests.get(
            f"{BOK_ECOS_BASE_URL}/KeyStatisticList/{api_key}/json/kr/1/{max(1, min(limit, 100))}",
            headers=DEFAULT_HEADERS,
            timeout=timeout_seconds,
        ).json()
    except Exception as exc:
        return f"<BOK ECOS unavailable: {type(exc).__name__}>"

    rows = ((payload or {}).get("KeyStatisticList") or {}).get("row") or []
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


def fetch_korean_policy_feeds(
    curr_date: str | None = None,
    *,
    limit_per_source: int = 4,
    include_ecos: bool = True,
    include_motie: bool = True,
    source_timeout_seconds: float = POLICY_FEED_SOURCE_TIMEOUT_SECONDS,
    allow_secondary_urls: bool = True,
) -> str:
    del curr_date
    task_specs = [
        (
            "bok_policy",
            lambda: fetch_bok_monetary_policy_updates(
                limit=limit_per_source,
                timeout_seconds=source_timeout_seconds,
            ),
        ),
        (
            "mofe",
            lambda: fetch_mofe_press_releases(
                limit=limit_per_source,
                timeout_seconds=source_timeout_seconds,
                allow_secondary_urls=allow_secondary_urls,
            ),
        ),
    ]
    if include_motie:
        task_specs.append(
            (
                "motie",
                lambda: fetch_motie_press_releases(
                    limit=limit_per_source,
                    timeout_seconds=source_timeout_seconds,
                    allow_secondary_urls=allow_secondary_urls,
                ),
            ),
        )
    if include_ecos:
        task_specs.insert(
            1,
            (
                "bok_ecos",
                lambda: fetch_bok_ecos_key_statistics(
                    limit=max(4, limit_per_source * 2),
                    timeout_seconds=source_timeout_seconds,
                ),
            ),
        )
    sections: dict[str, str] = {}
    with ThreadPoolExecutor(max_workers=len(task_specs)) as executor:
        futures = {
            name: executor.submit(task)
            for name, task in task_specs
        }
        for name, future in futures.items():
            try:
                sections[name] = str(future.result() or "").strip()
            except Exception as exc:
                sections[name] = f"<{name} policy feed unavailable: {type(exc).__name__}>"
    ordered_sections = [
        sections.get(name, "").strip()
        for name, _ in task_specs
        if sections.get(name, "").strip()
    ]
    return "\n\n".join(ordered_sections).strip()
