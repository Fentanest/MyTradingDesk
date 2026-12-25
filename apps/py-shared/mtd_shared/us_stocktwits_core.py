"""Pure StockTwits types, normalization, parsing, and rendering helpers.

Network transport, timing, and persistence stay in the context-service and
TradingAgents adapters. This module is deterministic and side-effect free.
"""

from __future__ import annotations

import html
from collections.abc import Callable
from datetime import UTC, datetime, timedelta
from typing import Any


class StocktwitsHTTPError(RuntimeError):
    def __init__(self, code: int):
        super().__init__(f"HTTP {code}")
        self.code = code


def stocktwits_symbol(
    ticker: str,
    *,
    crypto_base: Callable[[str], str | None] | None = None,
) -> str:
    """Map a crypto pair to StockTwits' ``<BASE>.X`` convention.

    StockTwits lists crypto as ``BTC.X`` (Yahoo's ``BTC-USD`` form 404s), so any
    crypto symbol resolves to its base plus ``.X``; other symbols pass through
    upper-cased, which keeps dashed class shares such as ``BRK-B`` intact.
    """
    base = crypto_base(ticker) if crypto_base is not None else None
    return f"{base}.X" if base else ticker.strip().upper()


def format_stocktwits_fetch_error(
    exc: Exception,
    *,
    stream_name: str = "StockTwits",
) -> str:
    if isinstance(exc, StocktwitsHTTPError) and exc.code == 403:
        return (
            "<stocktwits unavailable: public "
            f"{stream_name} stream is currently "
            "protected by Cloudflare for this network path>"
        )
    if isinstance(exc, StocktwitsHTTPError):
        return f"<stocktwits unavailable: HTTP {exc.code}>"
    return f"<stocktwits unavailable: {type(exc).__name__}>"


def stocktwits_message_created_at(message: Any) -> datetime | None:
    """Parse a message's ISO 8601 ``created_at``; None when missing or malformed."""
    if not isinstance(message, dict):
        return None
    raw = message.get("created_at")
    if not raw:
        return None
    try:
        return datetime.fromisoformat(str(raw).replace("Z", "+00:00"))
    except (ValueError, TypeError):
        return None


def stocktwits_message_body(message: Any) -> str:
    """The message text; the API serves it HTML-escaped (``&amp;``, ``&#39;``)."""
    if not isinstance(message, dict):
        return ""
    return html.unescape(message.get("body") or "")


def _to_utc(dt: datetime) -> datetime:
    return dt.replace(tzinfo=UTC) if dt.tzinfo is None else dt.astimezone(UTC)


def _in_window(pub_dt: datetime | None, start_dt: datetime, end_dt: datetime) -> bool:
    end = _to_utc(end_dt)
    if pub_dt is not None:
        return _to_utc(start_dt) <= _to_utc(pub_dt) < end + timedelta(days=1)
    return end >= datetime.now(UTC) - timedelta(days=1)


def filter_stocktwits_messages_window(
    messages: list[dict],
    start_date: str | None,
    end_date: str | None,
    *,
    created_at: Callable[[Any], datetime | None] = stocktwits_message_created_at,
) -> list[dict]:
    """Trim messages to the requested half-open analysis date window."""
    if not (start_date and end_date):
        return messages
    start_dt = datetime.strptime(start_date, "%Y-%m-%d")
    end_dt = datetime.strptime(end_date, "%Y-%m-%d")
    return [
        message
        for message in messages
        if _in_window(created_at(message), start_dt, end_dt)
    ]


def parse_stocktwits_published_timestamp(value: object) -> float | None:
    if not isinstance(value, str):
        return None
    try:
        parsed = datetime.fromisoformat(value.strip())
        return parsed.timestamp() if parsed.tzinfo is not None else None
    except (ValueError, OverflowError, OSError):
        return None


def message_record(
    message: dict,
    *,
    parse_timestamp: Callable[[object], float | None] | None = None,
) -> dict:
    parse_ts = parse_timestamp or parse_stocktwits_published_timestamp
    created = message.get("created_at", "")
    user = message.get("user")
    username = user.get("username") if isinstance(user, dict) else None
    entities = message.get("entities")
    sentiment_obj = entities.get("sentiment") if isinstance(entities, dict) else None
    sentiment = sentiment_obj.get("basic") if isinstance(sentiment_obj, dict) else None
    body = message.get("body")
    message_id = message.get("id")
    return {
        "record_id": message_id if type(message_id) in (int, str) else "",
        "created_utc": parse_ts(created),
        "created_at": created if isinstance(created, str) else "",
        "user": username if isinstance(username, str) else "?",
        "sentiment": sentiment if isinstance(sentiment, str) else None,
        "body": body if isinstance(body, str) else "",
    }


def render_stocktwits_messages(
    messages: list[dict],
    *,
    timed: bool = False,
    raw: bool = False,
) -> str:
    lines: list[str] = []
    bullish = bearish = unlabeled = 0
    for message in messages:
        if raw:
            created = message.get("created_at", "")
            user_obj = message.get("user")
            user = user_obj.get("username", "?") if isinstance(user_obj, dict) else "?"
            entities = message.get("entities") or {}
            sentiment_obj = entities.get("sentiment") or {}
            sentiment = sentiment_obj.get("basic") if isinstance(sentiment_obj, dict) else None
            body = stocktwits_message_body(message)
        else:
            created = message["published_at"] if timed else message["created_at"]
            user = message.get("user", "?")
            sentiment = message.get("sentiment")
            body = message["body"]

        body = body.replace("\n", " ").strip()
        if len(body) > 280:
            body = body[:280] + "…"

        if sentiment == "Bullish":
            bullish += 1
            tag = "Bullish"
        elif sentiment == "Bearish":
            bearish += 1
            tag = "Bearish"
        else:
            unlabeled += 1
            tag = "no-label"
        lines.append(f"[{created} · @{user} · {tag}] {body}")

    total = bullish + bearish + unlabeled
    bull_pct = round(100 * bullish / total) if total else 0
    bear_pct = round(100 * bearish / total) if total else 0
    summary = (
        f"Bullish: {bullish} ({bull_pct}%) · "
        f"Bearish: {bearish} ({bear_pct}%) · "
        f"Unlabeled: {unlabeled} · "
        f"Total: {total} most-recent messages"
    )
    return summary + "\n\n" + "\n".join(lines)


__all__ = [
    "StocktwitsHTTPError",
    "filter_stocktwits_messages_window",
    "format_stocktwits_fetch_error",
    "message_record",
    "parse_stocktwits_published_timestamp",
    "render_stocktwits_messages",
    "stocktwits_message_body",
    "stocktwits_message_created_at",
    "stocktwits_symbol",
]
