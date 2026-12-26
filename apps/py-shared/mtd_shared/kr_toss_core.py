"""Pure TossInvest community parsing and Markdown formatting helpers.

Network transport, timing budgets, environment exports, and filesystem reads
stay in the context-service and TradingAgents Toss adapters. This module only
contains deterministic helpers that can be shared between both services.
"""

from __future__ import annotations

import html
import json
import re
import uuid
from collections.abc import Callable
from typing import Any
from urllib.parse import urljoin

from .kr_web_common import normalize_text, safe_date, stock_code_from_ticker


def anonymous_toss_cookie() -> str:
    return f"deviceId={uuid.uuid4()}; XSRF-TOKEN={uuid.uuid4()}; _browserId={uuid.uuid4().hex}"


def toss_html_matches_ticker(html_text: str, ticker: str) -> bool:
    stock_code = stock_code_from_ticker(ticker)
    if not stock_code:
        return False
    markers = (
        f"/stocks/A{stock_code}/",
        f"/stocks/A{stock_code}\"",
        f"/stocks/{stock_code}\"",
        f"stock/{stock_code}",
        "community/posts/",
        f">{stock_code}<",
    )
    if f"A{stock_code}" in html_text or f"/stocks/{stock_code}" in html_text:
        return True
    return any(marker in html_text for marker in markers[:4])


def parse_toss_community_html(
    html_text: str,
    *,
    ticker: str,
    limit: int,
    source_label: str,
    normalize_text: Callable[[str], str] = normalize_text,
    safe_date: Callable[[str], str] = safe_date,
) -> str:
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


def extract_toss_public_api_comment_results(payload: Any) -> list[dict[str, Any]]:
    if not isinstance(payload, dict):
        return []
    result = payload.get("result")
    if not isinstance(result, dict):
        return []
    results = result.get("results")
    if not isinstance(results, list):
        return []
    return [item for item in results if isinstance(item, dict)]


def parse_toss_public_api_comment(
    item: dict[str, Any],
    *,
    board_topic: str = "",
    normalize_text: Callable[[str], str] = normalize_text,
    safe_date: Callable[[str], str] = safe_date,
) -> dict[str, Any]:
    author_obj = item.get("author") if isinstance(item.get("author"), dict) else {}
    author = normalize_text(str(author_obj.get("nickname", "")))
    message = item.get("message") if isinstance(item.get("message"), dict) else {}
    title = normalize_text(str(message.get("title", "")))
    body = normalize_text(str(message.get("message", "")))
    created_at = safe_date(str(item.get("createdAt", "")))
    board = item.get("board") if isinstance(item.get("board"), dict) else {}
    topic = normalize_text(str(board.get("topic", ""))) or board_topic
    statistics = item.get("statistic") if isinstance(item.get("statistic"), dict) else {}
    execution = item.get("execution") if isinstance(item.get("execution"), dict) else {}
    holding = item.get("holding") if isinstance(item.get("holding"), dict) else {}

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

    return {
        "comment_id": item.get("commentId"),
        "author": author,
        "title": title,
        "body": body,
        "created_at": created_at,
        "topic": topic,
        "statistics": statistics,
        "holding_status": normalize_text(str(holding.get("shareHoldingStatus", ""))),
        "trade_lines": trade_lines,
    }


def format_toss_public_api_comments(
    ticker: str,
    results: list[dict[str, Any]],
    *,
    subject_id: str,
    board_topic: str = "",
    limit: int = 5,
    normalize_text: Callable[[str], str] = normalize_text,
    safe_date: Callable[[str], str] = safe_date,
) -> str:
    lines = [
        f"## Toss Securities community for {ticker}",
        "- Source: public TossInvest API",
        f"- Subject ID: {subject_id}",
        "",
    ]

    parsed = 0
    seen_ids: set[str] = set()
    for item in results:
        if not isinstance(item, dict):
            continue
        comment = parse_toss_public_api_comment(
            item,
            board_topic=board_topic,
            normalize_text=normalize_text,
            safe_date=safe_date,
        )
        comment_id = comment["comment_id"]
        dedupe_key = str(comment_id) if comment_id not in (None, "") else ""
        if dedupe_key:
            if dedupe_key in seen_ids:
                continue
            seen_ids.add(dedupe_key)

        title = comment["title"]
        body = comment["body"]
        author = comment["author"]
        topic = comment["topic"]
        created_at = comment["created_at"]
        statistics = comment["statistics"]
        holding_status = comment["holding_status"]
        trade_lines = comment["trade_lines"]

        body_lines = body.splitlines()
        first_line = body_lines[0][:80] if body_lines else ""
        lines.append(f"### {title or first_line or '(community post)'}")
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


def format_toss_deferred_metadata(
    ticker: str,
    *,
    company_query: str = "",
    normalize_text: Callable[[str], str] = normalize_text,
) -> str:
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


def format_toss_deferred_comment_feed(
    ticker: str,
    *,
    subject_id: str,
    board_topic: str = "",
) -> str:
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


def toss_community_unavailable_message() -> str:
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


__all__ = [
    "anonymous_toss_cookie",
    "extract_toss_public_api_comment_results",
    "format_toss_deferred_comment_feed",
    "format_toss_deferred_metadata",
    "format_toss_public_api_comments",
    "parse_toss_community_html",
    "parse_toss_public_api_comment",
    "toss_community_unavailable_message",
    "toss_html_matches_ticker",
]
