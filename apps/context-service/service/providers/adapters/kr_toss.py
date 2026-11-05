from __future__ import annotations

import html
import json
import logging
import os
import re
import time
import uuid
from pathlib import Path
from typing import Any
from urllib.parse import urljoin

import requests

from .kr_web_common import (
    DEFAULT_HEADERS,
    fetch_text,
    normalize_text,
    request_text,
    safe_date,
    stock_code_from_ticker,
)

TOSS_PUBLIC_API_TOTAL_BUDGET_SECONDS = 6.0
TOSS_PUBLIC_API_STEP_TIMEOUT_SECONDS = 3.0
TOSS_PUBLIC_HTML_FALLBACK_TIMEOUT_SECONDS = 0.5
logger = logging.getLogger(__name__)


def _anonymous_toss_cookie() -> str:
    return f"deviceId={uuid.uuid4()}; XSRF-TOKEN={uuid.uuid4()}; _browserId={uuid.uuid4().hex}"


def _toss_html_matches_ticker(html_text: str, ticker: str) -> bool:
    stock_code = stock_code_from_ticker(ticker)
    if not stock_code:
        return False
    markers = (
        f"/stocks/A{stock_code}/",
        f"/stocks/A{stock_code}\"",
        f"/stocks/{stock_code}\"",
        f"stock/{stock_code}",
        f"community/posts/",
        f">{stock_code}<",
    )
    if f"A{stock_code}" in html_text or f"/stocks/{stock_code}" in html_text:
        return True
    return any(marker in html_text for marker in markers[:4])


def _parse_toss_community_html(html_text: str, *, ticker: str, limit: int, source_label: str) -> str:
    json_ld_blocks = re.findall(
        r'<script[^>]+type="application/ld\+json"[^>]*>(.*?)</script>',
        html_text,
        flags=re.I | re.S,
    )
    for block in json_ld_blocks:
        raw_block = html.unescape(block).strip()
        if not raw_block:
            continue
        try:
            payload = json.loads(raw_block)
        except Exception:
            continue

        candidates = payload if isinstance(payload, list) else [payload]
        for candidate in candidates:
            if not isinstance(candidate, dict) or candidate.get("@type") != "QAPage":
                continue
            main_entity = candidate.get("mainEntity")
            if not isinstance(main_entity, dict):
                continue
            answers = main_entity.get("suggestedAnswer")
            if not isinstance(answers, list) or not answers:
                continue

            lines = [f"## Toss Securities community for {ticker}", f"- Source: {source_label}", ""]
            parsed = 0
            for answer in answers:
                if not isinstance(answer, dict):
                    continue
                body = normalize_text(str(answer.get("text", "")))
                if not body:
                    continue
                title = body.splitlines()[0].strip()[:80] or "(community post)"
                author = ""
                author_obj = answer.get("author")
                if isinstance(author_obj, dict):
                    author = normalize_text(str(author_obj.get("name", "")))
                written_at = safe_date(str(answer.get("dateCreated", "")))
                link = str(answer.get("url", "")).strip()
                upvotes = str(answer.get("upvoteCount", "")).strip()

                lines.append(f"### {title}")
                if author:
                    lines.append(f"- Author: {author}")
                if written_at:
                    lines.append(f"- Written at: {written_at}")
                if link:
                    lines.append(f"- Link: {link}")
                if upvotes:
                    lines.append(f"- Upvotes: {upvotes}")
                lines.append(f"- Content excerpt: {body[:900]}")
                lines.append("")
                parsed += 1
                if parsed >= limit:
                    break

            if parsed:
                return "\n".join(lines).strip()

    entries = re.findall(
        r'(<a[^>]+href="/community/posts/\d+"[\s\S]*?</a>)',
        html_text,
        flags=re.S,
    )
    if not entries:
        return ""

    lines = [f"## Toss Securities community for {ticker}", f"- Source: {source_label}", ""]
    parsed = 0
    for entry in entries:
        href_match = re.search(r'href="(/community/posts/\d+)"', entry)
        label_match = re.search(r'<label class="_174waef6"[^>]*>(.*?)</label>', entry, flags=re.S)
        time_match = re.search(r'<time[^>]+datetime="([^"]+)"', entry)
        content_block = re.search(r'<div class="_174waef7">(.*?)</div>\s*</div>\s*</article>', entry, flags=re.S)
        if not href_match or not label_match or not content_block:
            continue

        label_texts = [
            normalize_text(text)
            for text in re.findall(r"<span[^>]*>(.*?)</span>", label_match.group(1), flags=re.S)
        ]
        label_texts = [text for text in label_texts if text]
        if not label_texts:
            continue
        author = label_texts[0]
        badges = [
            text
            for text in label_texts[1:]
            if text
            and not re.search(r"(분|시간|일)\s*$", text)
            and not re.match(r"^\d+\s*(분|시간|일)$", text)
            and text != "수정됨"
        ]

        title_match = re.search(
            r'<span[^>]*style="display: block;[^"]*"[^>]*>(.*?)</span>',
            content_block.group(1),
            flags=re.S,
        )
        body_match = re.search(
            r'<span class="[^"]*_1yo0nnj0[^"]*"[^>]*>(.*?)</span>',
            content_block.group(1),
            flags=re.S,
        )
        title = normalize_text(title_match.group(1) if title_match else "")
        body = normalize_text(body_match.group(1) if body_match else "")

        trade_section = re.search(r'<section class="_1xpvgh71">(.*?)</section>', entry, flags=re.S)
        trade_lines: list[str] = []
        if trade_section:
            for text in re.findall(r"<span[^>]*>(.*?)</span>", trade_section.group(1), flags=re.S):
                cleaned = normalize_text(text)
                if cleaned and cleaned not in trade_lines:
                    trade_lines.append(cleaned)

        lines.append(f"### {title or '(untitled post)'}")
        lines.append(f"- Author: {author}")
        if badges:
            lines.append(f"- Badges: {', '.join(badges)}")
        if time_match:
            lines.append(f"- Written at: {safe_date(time_match.group(1))}")
        lines.append(f"- Link: {urljoin('https://tossinvest.com', href_match.group(1))}")
        if body:
            lines.append(f"- Content excerpt: {body[:900]}")
        if trade_lines:
            lines.append(f"- Trade context: {' | '.join(trade_lines[:4])}")
        lines.append("")
        parsed += 1
        if parsed >= limit:
            break

    return "\n".join(lines).strip() if parsed else ""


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
            lines = [
                f"## Toss Securities community for {ticker}",
                "- Source: deferred in full bundle",
            ]
            topic = normalize_text(company_query or "")
            if topic:
                lines.append(f"- Topic: {topic}")
            lines.extend(
                [
                    "- Status: deferred in full bundle",
                    "- Note: direct community panel fetches Toss metadata and the richer comment feed on demand.",
                    "",
                ]
            )
            return "\n".join(lines).strip()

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
            lines = [
                f"## Toss Securities community for {ticker}",
                "- Source: public TossInvest API metadata",
                f"- Subject ID: {subject_id}",
            ]
            if board_topic:
                lines.append(f"- Topic: {board_topic}")
            lines.extend(
                [
                    "- Status: deferred in full bundle",
                    "- Note: direct community panel fetches the richer Toss comment feed on demand.",
                    "",
                ]
            )
            return "\n".join(lines).strip()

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
                payload = response.json().get("result", {})
                candidate_results = payload.get("results", [])
                if isinstance(candidate_results, list) and candidate_results:
                    results = candidate_results
                    break
            except Exception as exc:
                logger.warning("Toss comments failed for %s: %s", stock_code, type(exc).__name__)
                continue

        if not results:
            return ""

        lines = [
            f"## Toss Securities community for {ticker}",
            "- Source: public TossInvest API",
            f"- Subject ID: {subject_id}",
            "",
        ]

        parsed = 0
        for item in results:
            if not isinstance(item, dict):
                continue

            comment_id = item.get("commentId")
            author = normalize_text(str(item.get("author", {}).get("nickname", "")))
            message = item.get("message", {}) if isinstance(item.get("message"), dict) else {}
            title = normalize_text(str(message.get("title", "")))
            body = normalize_text(str(message.get("message", "")))
            created_at = safe_date(str(item.get("createdAt", "")))
            board = item.get("board", {}) if isinstance(item.get("board"), dict) else {}
            topic = normalize_text(str(board.get("topic", ""))) or board_topic
            statistics = item.get("statistic", {}) if isinstance(item.get("statistic"), dict) else {}
            execution = item.get("execution", {}) if isinstance(item.get("execution"), dict) else {}
            holding = item.get("holding", {}) if isinstance(item.get("holding"), dict) else {}
            trade_lines: list[str] = []

            if execution:
                order_side = normalize_text(str(execution.get("orderSide", "")))
                quantity = execution.get("quantity")
                average_price = execution.get("averageExecutionPriceKrw") or execution.get("averageExecutionPriceUsd")
                executed_at = safe_date(str(execution.get("executedAt", "")))
                stock_name = normalize_text(str(execution.get("stockName", "")))
                if stock_name:
                    trade_lines.append(stock_name)
                if order_side:
                    trade_lines.append(order_side)
                if quantity not in (None, ""):
                    trade_lines.append(f"qty={quantity}")
                if average_price not in (None, ""):
                    trade_lines.append(f"avg={average_price}")
                if executed_at:
                    trade_lines.append(f"at={executed_at}")

            holding_status = normalize_text(str(holding.get("shareHoldingStatus", "")))

            lines.append(f"### {title or body.splitlines()[0][:80] or '(community post)'}")
            if author:
                lines.append(f"- Author: {author}")
            if topic:
                lines.append(f"- Topic: {topic}")
            if created_at:
                lines.append(f"- Written at: {created_at}")
            if comment_id:
                lines.append(f"- Link: https://www.tossinvest.com/community/posts/{comment_id}")
            stat_parts = []
            if statistics.get("likeCount") is not None:
                stat_parts.append(f"likes={statistics.get('likeCount')}")
            if statistics.get("replyCount") is not None:
                stat_parts.append(f"replies={statistics.get('replyCount')}")
            if statistics.get("readCount") is not None:
                stat_parts.append(f"reads={statistics.get('readCount')}")
            if stat_parts:
                lines.append(f"- Stats: {' | '.join(stat_parts)}")
            if holding_status:
                lines.append(f"- Holding status: {holding_status}")
            if body:
                lines.append(f"- Content excerpt: {body[:900]}")
            if trade_lines:
                lines.append(f"- Trade context: {' | '.join(trade_lines[:5])}")
            lines.append("")
            parsed += 1
            if parsed >= limit:
                break

        return "\n".join(lines).strip() if parsed else ""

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

    return (
        "## Toss Securities community\n"
        "Status: unavailable\n"
        "Details: the DOM structure is parseable, but public TossInvest stock "
        "pages do not consistently expose community posts server-side. To "
        "ingest Toss community content reliably, provide a logged-in browser "
        "export and set `TOSSINVEST_COMMUNITY_EXPORT_PATH`, place per-ticker "
        "exports under `TOSSINVEST_COMMUNITY_EXPORT_DIR`, or set "
        "`TOSSINVEST_COMMUNITY_HTML` to a captured HTML snippet for the current ticker.\n"
    )
