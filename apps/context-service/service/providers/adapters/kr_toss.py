from __future__ import annotations

import logging
import os
import time
from pathlib import Path
from typing import Any

import requests
from mtd_shared.kr_toss_core import (
    anonymous_toss_cookie,
    extract_toss_public_api_comment_results,
    format_toss_deferred_comment_feed,
    format_toss_deferred_metadata,
    format_toss_public_api_comments,
    parse_toss_community_html,
    toss_community_unavailable_message,
    toss_html_matches_ticker,
)

from .kr_web_common import (
    DEFAULT_HEADERS,
    fetch_text,
    normalize_text,
    stock_code_from_ticker,
)

TOSS_PUBLIC_API_TOTAL_BUDGET_SECONDS = 6.0
TOSS_PUBLIC_API_STEP_TIMEOUT_SECONDS = 3.0
TOSS_PUBLIC_HTML_FALLBACK_TIMEOUT_SECONDS = 0.5
logger = logging.getLogger(__name__)


def _anonymous_toss_cookie() -> str:
    return anonymous_toss_cookie()


def _toss_html_matches_ticker(html_text: str, ticker: str) -> bool:
    return toss_html_matches_ticker(html_text, ticker)


def _parse_toss_community_html(html_text: str, *, ticker: str, limit: int, source_label: str) -> str:
    return parse_toss_community_html(
        html_text,
        ticker=ticker,
        limit=limit,
        source_label=source_label,
    )


def fetch_toss_stock_community(
    ticker: str,
    company_query: str | None = None,
    *,
    limit: int = 5,
    total_budget_seconds: float | None = None,
    step_timeout_seconds: float | None = None,
    allow_public_html_fallback: bool = True,
    defer_comment_feed: bool = False,
    defer_metadata_lookup: bool = False,
) -> str:
    started_at = time.monotonic()
    total_budget = (
        total_budget_seconds
        if total_budget_seconds is not None
        else TOSS_PUBLIC_API_TOTAL_BUDGET_SECONDS
    )
    step_budget = (
        step_timeout_seconds
        if step_timeout_seconds is not None
        else TOSS_PUBLIC_API_STEP_TIMEOUT_SECONDS
    )

    def _remaining_timeout() -> float:
        remaining = total_budget - (time.monotonic() - started_at)
        if remaining <= 0:
            return 0.0
        return min(step_budget, remaining)

    def _fetch_toss_public_api() -> str:
        stock_code = stock_code_from_ticker(ticker)
        if not stock_code:
            return ""

        if defer_metadata_lookup:
            return format_toss_deferred_metadata(ticker, company_query=company_query or "")

        request_headers = dict(DEFAULT_HEADERS)
        request_headers.update(
            {
                "Origin": "https://www.tossinvest.com",
                "Referer": f"https://www.tossinvest.com/stocks/A{stock_code}/community",
                # 토스 공개 API 는 쿠키가 없으면 400(invalid-request)을 돌려준다
                # (2026-11-03 실측). 브라우저가 스스로 만드는 익명 쿠키 3종이면 충분하다.
                "Cookie": _anonymous_toss_cookie(),
            }
        )

        subject_id = ""
        board_topic = ""
        try:
            stock_info_timeout = _remaining_timeout()
            if stock_info_timeout <= 0:
                return ""
            stock_info = requests.get(
                f"https://wts-info-api.tossinvest.com/api/v2/stock-infos/A{stock_code}",
                headers=request_headers,
                timeout=stock_info_timeout,
            )
            stock_info.raise_for_status()
            result = stock_info.json().get("result", {})
            subject_id = str(result.get("guid", "")).strip()
            board_topic = normalize_text(str(result.get("name", "")).strip())
        except Exception as exc:
            logger.warning("Toss metadata failed for %s: %s", stock_code, type(exc).__name__)
            return ""

        if not subject_id:
            return ""

        if defer_comment_feed:
            return format_toss_deferred_comment_feed(
                ticker,
                subject_id=subject_id,
                board_topic=board_topic,
            )

        results: list[dict[str, Any]] = []
        for base_url in (
            "https://wts-info-api.tossinvest.com",
            "https://wts-cert-api.tossinvest.com",
        ):
            comments_timeout = _remaining_timeout()
            if comments_timeout <= 0:
                break
            try:
                response = requests.get(
                    f"{base_url}/api/v4/comments",
                    params={
                        "subjectType": "STOCK",
                        "subjectId": subject_id,
                        "commentSortType": "POPULAR",
                    },
                    headers=request_headers,
                    timeout=comments_timeout,
                )
                response.raise_for_status()
                candidate_results = extract_toss_public_api_comment_results(response.json())
                if candidate_results:
                    results = candidate_results
                    break
            except Exception as exc:
                logger.warning("Toss comments failed for %s: %s", stock_code, type(exc).__name__)
                continue

        if not results:
            return ""

        return format_toss_public_api_comments(
            ticker,
            results,
            subject_id=subject_id,
            board_topic=board_topic,
            limit=limit,
        )

    export_path = os.environ.get("TOSSINVEST_COMMUNITY_EXPORT_PATH", "").strip()
    export_dir = os.environ.get("TOSSINVEST_COMMUNITY_EXPORT_DIR", "").strip()
    html_payload = os.environ.get("TOSSINVEST_COMMUNITY_HTML", "").strip()
    export_warning = ""

    public_api_result = _fetch_toss_public_api()
    if public_api_result:
        return public_api_result

    if html_payload:
        parsed = (
            _parse_toss_community_html(html_payload, ticker=ticker, limit=limit, source_label="env:TOSSINVEST_COMMUNITY_HTML")
            if _toss_html_matches_ticker(html_payload, ticker)
            else ""
        )
        if parsed:
            return parsed
    stock_code = stock_code_from_ticker(ticker)
    if export_dir and stock_code:
        base_dir = Path(export_dir)
        candidates = [
            base_dir / f"A{stock_code}.html",
            base_dir / f"{stock_code}.html",
            base_dir / f"{ticker.upper()}.html",
        ]
        for path in candidates:
            if not path.exists():
                continue
            text = path.read_text(encoding="utf-8", errors="ignore")
            if not _toss_html_matches_ticker(text, ticker):
                continue
            parsed = _parse_toss_community_html(text, ticker=ticker, limit=limit, source_label=f"file:{path}")
            if parsed:
                return parsed
    if export_path:
        path = Path(export_path)
        if path.exists():
            text = path.read_text(encoding="utf-8", errors="ignore")
            parsed = (
                _parse_toss_community_html(text, ticker=ticker, limit=limit, source_label=f"file:{path}")
                if _toss_html_matches_ticker(text, ticker)
                else ""
            )
            if parsed:
                return parsed
            excerpt = normalize_text(text)[:2000]
            export_warning = (
                f"## Toss Securities community export for {ticker}\n"
                f"- Source file: {path}\n"
                f"- Warning: export file either did not match ticker {ticker} or did not contain parseable community posts, so it was not used as live data.\n"
                f"- Content excerpt: {excerpt}\n"
            )

    if allow_public_html_fallback and stock_code:
        public_timeout = min(_remaining_timeout(), TOSS_PUBLIC_HTML_FALLBACK_TIMEOUT_SECONDS)
        if public_timeout > 0:
            public_url = f"https://tossinvest.com/stocks/A{stock_code}/community"
            try:
                text = fetch_text(public_url, timeout=public_timeout)
            except Exception:
                text = ""
            if "/community/posts/" in text:
                parsed = _parse_toss_community_html(text, ticker=ticker, limit=limit, source_label=public_url)
                if parsed:
                    return parsed

    if export_warning:
        return export_warning

    return toss_community_unavailable_message()
