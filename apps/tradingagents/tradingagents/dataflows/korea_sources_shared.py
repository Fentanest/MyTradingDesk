from __future__ import annotations

import re
from collections.abc import Iterable

import requests
from mtd_shared.kr_web_common import (
    normalize_text,
    safe_date,
    stock_code_from_ticker,
    truncate_text,
)


def fmkorea_headers() -> dict[str, str]:
    return {
        "Accept": (
            "text/html,application/xhtml+xml,application/xml;q=0.9,"
            "image/avif,image/webp,image/apng,*/*;q=0.8,"
            "application/signed-exchange;v=b3;q=0.7"
        ),
        "Accept-Language": "ko-KR,ko;q=0.9,en-US;q=0.8,en;q=0.7",
        "Cache-Control": "max-age=0",
        "Pragma": "no-cache",
        "Priority": "u=0, i",
        "Referer": "https://www.naver.com/",
        "Sec-CH-UA": '"Chromium";v="136", "Google Chrome";v="136", "Not.A/Brand";v="99"',
        "Sec-CH-UA-Mobile": "?0",
        "Sec-CH-UA-Platform": '"Windows"',
        "Sec-Fetch-Dest": "document",
        "Sec-Fetch-Mode": "navigate",
        "Sec-Fetch-Site": "cross-site",
        "Sec-Fetch-User": "?1",
        "Upgrade-Insecure-Requests": "1",
    }


def is_fmkorea_security_page(text: str) -> bool:
    body = text or ""
    return "에펨코리아 보안 시스템" in body or "보안 시스템에 의한 자동 차단" in body


def format_request_exception(exc: requests.RequestException) -> str:
    message = " ".join(str(exc).split())
    if not message:
        return type(exc).__name__
    return f"{type(exc).__name__}: {message}"


def format_fmkorea_failure(response: requests.Response) -> str:
    parts = [f"HTTP {response.status_code}"]
    if is_fmkorea_security_page(response.text):
        parts.append("FMKorea security page")
    retry_after = (response.headers.get("Retry-After") or "").strip()
    if retry_after:
        parts.append(f"Retry-After {retry_after}s")
    return ", ".join(parts)


def keyword_variants(query_terms: Iterable[str]) -> list[tuple[str, str]]:
    variants: list[tuple[str, str]] = []
    seen: set[tuple[str, str]] = set()

    for raw_term in query_terms:
        term = str(raw_term or "").strip()
        if not term:
            continue

        candidates = {term}
        if "." in term:
            candidates.add(term.split(".", 1)[0])

        for candidate in list(candidates):
            compact = re.sub(r"[\s._-]+", "", candidate)
            if compact:
                candidates.add(compact)

        for candidate in candidates:
            normalized = candidate.strip().lower()
            compact = re.sub(r"[\s._-]+", "", normalized)
            if len(compact) < 2:
                continue
            key = (normalized, compact)
            if key in seen:
                continue
            seen.add(key)
            variants.append(key)

    return variants


def matches_query_terms(text: str, query_terms: Iterable[str]) -> bool:
    variants = keyword_variants(query_terms)
    if not variants:
        return True

    normalized = (text or "").lower()
    compact = re.sub(r"[\s._-]+", "", normalized)
    return any(
        needle in normalized or compact_needle in compact
        for needle, compact_needle in variants
    )


def toss_html_matches_ticker(html_text: str, ticker: str) -> bool:
    stock_code = stock_code_from_ticker(ticker)
    if not stock_code:
        return False
    markers = (
        f"/stocks/A{stock_code}/",
        f"/stocks/A{stock_code}\"",
        f"/stocks/{stock_code}",
        f"stock/{stock_code}",
        "community/posts/",
        f">{stock_code}<",
    )
    if f"A{stock_code}" in html_text or f"/stocks/{stock_code}" in html_text:
        return True
    return any(marker in html_text for marker in markers[:4])


__all__ = [
    "format_fmkorea_failure",
    "format_request_exception",
    "fmkorea_headers",
    "is_fmkorea_security_page",
    "keyword_variants",
    "matches_query_terms",
    "normalize_text",
    "safe_date",
    "stock_code_from_ticker",
    "toss_html_matches_ticker",
    "truncate_text",
]
