from __future__ import annotations

from typing import Any, Callable
from urllib.parse import urljoin
import re
from xml.etree import ElementTree


def _fetch_xml_root(
    url: str,
    *,
    method: str = "GET",
    data: dict[str, Any] | None = None,
    verify: bool = True,
    fetch_text: Callable[..., str],
) -> ElementTree.Element:
    text = fetch_text(url, method=method, data=data, verify=verify)
    return ElementTree.fromstring(text.encode("utf-8"))


def fetch_mofe_press_releases(
    *,
    limit: int = 5,
    fetch_text: Callable[..., str],
    mofe_press_rss_urls: tuple[str, ...],
) -> str:
    root = None
    last_exc: Exception | None = None
    for url in mofe_press_rss_urls:
        try:
            root = _fetch_xml_root(url, verify=False, fetch_text=fetch_text)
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
    fetch_text: Callable[..., str],
    motie_press_rss_urls: tuple[str, ...],
) -> str:
    root = None
    last_exc: Exception | None = None
    for url in motie_press_rss_urls:
        try:
            root = _fetch_xml_root(url, method="POST", verify=False, fetch_text=fetch_text)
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


def fetch_bok_monetary_policy_updates(
    *,
    limit: int = 5,
    fetch_text: Callable[..., str],
    normalize_text: Callable[[str], str],
    bok_policy_page_url: str,
) -> str:
    try:
        html_text = fetch_text(bok_policy_page_url)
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
        title = normalize_text(raw_title)
        if title in seen:
            continue
        seen.add(title)
        lines.append(f"### {title}")
        lines.append(f"- Link: {urljoin('https://www.bok.or.kr', href.replace('&amp;', '&'))}")
        lines.append("")
        if len(seen) >= limit:
            break
    return "\n".join(lines).strip()


def fetch_bok_ecos_key_statistics(
    *,
    limit: int = 12,
    requests_module: Any,
    default_headers: dict[str, str],
    bok_ecos_base_url: str,
    bok_ecos_api_key_env: str,
    bok_ecos_api_key: Callable[[], str | None],
) -> str:
    api_key = bok_ecos_api_key()
    if not api_key:
        return f"<BOK ECOS unavailable: {bok_ecos_api_key_env} not set>"

    try:
        payload = requests_module.get(
            f"{bok_ecos_base_url}/KeyStatisticList/{api_key}/json/kr/1/{max(1, min(limit, 100))}",
            headers=default_headers,
            timeout=20,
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
    fetch_bok_monetary_policy_updates: Callable[..., str],
    fetch_bok_ecos_key_statistics: Callable[..., str],
    fetch_mofe_press_releases: Callable[..., str],
    fetch_motie_press_releases: Callable[..., str],
) -> str:
    del curr_date
    sections = [
        fetch_bok_monetary_policy_updates(limit=limit_per_source),
        fetch_bok_ecos_key_statistics(limit=max(4, limit_per_source * 2)),
        fetch_mofe_press_releases(limit=limit_per_source),
        fetch_motie_press_releases(limit=limit_per_source),
    ]
    return "\n\n".join(section for section in sections if section).strip()
