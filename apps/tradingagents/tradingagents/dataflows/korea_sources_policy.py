from __future__ import annotations

from collections.abc import Callable
from typing import Any
from xml.etree import ElementTree

from mtd_shared.kr_policy_core import (
    format_bok_ecos_key_statistics,
    format_bok_monetary_policy_updates,
    format_korean_policy_feeds,
    format_ministry_press_releases,
    parse_bok_ecos_statistics,
    parse_bok_monetary_policy_items,
    parse_ministry_rss_items,
)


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


def _fetch_ministry_press_releases(
    *,
    ministry: str,
    urls: tuple[str, ...],
    method: str,
    limit: int,
    fetch_text: Callable[..., str],
) -> str:
    root = None
    last_exc: Exception | None = None
    for url in urls:
        try:
            root = _fetch_xml_root(
                url,
                method=method,
                verify=False,
                fetch_text=fetch_text,
            )
            break
        except Exception as exc:
            last_exc = exc
    if root is None:
        return f"<{ministry} official feed unavailable: {type(last_exc).__name__ if last_exc else 'UnknownError'}>"

    items = parse_ministry_rss_items(root)
    return format_ministry_press_releases(items, ministry=ministry, limit=limit)


def fetch_mofe_press_releases(
    *,
    limit: int = 5,
    fetch_text: Callable[..., str],
    mofe_press_rss_urls: tuple[str, ...],
) -> str:
    return _fetch_ministry_press_releases(
        ministry="MOFE",
        urls=mofe_press_rss_urls,
        method="GET",
        limit=limit,
        fetch_text=fetch_text,
    )


def fetch_motie_press_releases(
    *,
    limit: int = 5,
    fetch_text: Callable[..., str],
    motie_press_rss_urls: tuple[str, ...],
) -> str:
    return _fetch_ministry_press_releases(
        ministry="MOTIE",
        urls=motie_press_rss_urls,
        method="POST",
        limit=limit,
        fetch_text=fetch_text,
    )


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

    items = parse_bok_monetary_policy_items(html_text, normalize_text=normalize_text)
    return format_bok_monetary_policy_updates(items, limit=limit)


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

    rows = parse_bok_ecos_statistics(payload)
    return format_bok_ecos_key_statistics(rows, limit=limit)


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
    return format_korean_policy_feeds(sections)
