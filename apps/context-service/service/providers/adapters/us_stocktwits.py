"""StockTwits symbol-stream fetcher.

The context service keeps dated observations locally for bundle analysis.
The public stream transport remains compatible with undated adapter callers.
"""

from __future__ import annotations

import http.client
import json
import logging
from datetime import UTC, date, timedelta
from typing import Any
from urllib.error import HTTPError
from urllib.request import Request, urlopen

from . import _clock, us_social_store
from .us_symbols import crypto_base

logger = logging.getLogger(__name__)

_PUBLIC_STREAM_URL = "https://api.stocktwits.com/api/2/streams/symbol/{ticker}.json"
_UA = (
    "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 "
    "(KHTML, like Gecko) Chrome/136.0.0.0 Safari/537.36 "
    "mytradingdesk-context-service/0.1"
)
_REQUEST_HEADERS = {
    "User-Agent": _UA,
    "Accept": "application/json,text/plain,*/*",
    "Referer": "https://stocktwits.com/",
    "Origin": "https://stocktwits.com",
    "Accept-Language": "en-US,en;q=0.9,ko;q=0.8",
}
_CURL_CFFI_IMPERSONATE = "chrome136"


class StocktwitsHTTPError(RuntimeError):
    def __init__(self, code: int):
        super().__init__(f"HTTP {code}")
        self.code = code


def fetch_stocktwits_payload(ticker: str, timeout: float = 10.0) -> dict[str, Any]:
    """Fetch raw StockTwits JSON for ``ticker``.

    ``curl_cffi`` is tried first because it can successfully mimic a browser on
    paths where StockTwits' Cloudflare policy blocks generic server-side
    clients. If that path is unavailable, we fall back to ``urllib``.
    """

    symbol = _stocktwits_symbol(ticker)
    url = _PUBLIC_STREAM_URL.format(ticker=symbol)
    last_error: Exception | None = None

    for name, fetcher in (
        ("curl_cffi", _fetch_payload_via_curl_cffi),
        ("urllib", _fetch_payload_via_urllib),
    ):
        try:
            payload = fetcher(url, timeout)
        except Exception as exc:
            last_error = exc
            logger.warning("StockTwits fetch failed for %s via %s: %s", symbol, name, exc)
            continue
        if isinstance(payload, dict):
            return payload
        last_error = ValueError("unexpected payload type")

    if last_error is not None:
        raise last_error
    raise RuntimeError("unknown StockTwits fetch failure")


def fetch_stocktwits_messages(
    ticker: str,
    limit: int = 30,
    timeout: float = 10.0,
    *,
    analysis_date: str | date | None = None,
    look_back_days: int | None = None,
) -> str:
    symbol = _stocktwits_symbol(ticker)
    day = date.fromisoformat(analysis_date) if isinstance(analysis_date, str) else analysis_date
    today = _clock.et_now().date()
    messages: list[dict] = []
    live_error = None
    stream_is_empty = False
    observed_day = None
    if day is None or day >= today - timedelta(days=us_social_store.DEFAULT_SOCIAL_LOOKBACK_DAYS):
        try:
            payload = fetch_stocktwits_payload(ticker, timeout=timeout)
            raw_messages = payload.get("messages", [] if day is None else None)
            if not isinstance(raw_messages, list):
                raise ValueError("unexpected StockTwits stream payload")
            stream_is_empty = not raw_messages
            messages = [_message_record(message) for message in raw_messages if isinstance(message, dict)]
        except Exception as exc:
            live_error = _format_stocktwits_fetch_error(exc)
        else:
            observed_day = _clock.et_now().astimezone(UTC).date()
            us_social_store.append_records("stocktwits", symbol, messages)

    if day is None:
        if live_error:
            return live_error
        if not messages:
            return f"<no StockTwits messages found for ${ticker.upper()}>"
        return _render_messages(messages[:limit])

    start, lower, upper = us_social_store.publication_window("stocktwits", day, look_back_days)
    window = f"{start} through {day} UTC"
    stored = us_social_store.read_window("stocktwits", symbol, lower, upper)
    if not stored:
        if observed_day is not None and today <= day <= observed_day and (
            stream_is_empty or any(
                (created := message["created_utc"]) is not None and created <= lower
                for message in messages
            )
        ):
            return f"<no StockTwits messages found for ${symbol} in {window}>"
        return live_error or f"<StockTwits unavailable for ${symbol}: no observations stored for {window}>"

    header = f"StockTwits publication window: {window}"
    if live_error and day >= today:
        reason = live_error.removeprefix("<stocktwits unavailable: ").removesuffix(">")
        header = f"StockTwits live collection failed ({reason}). Showing locally stored messages for {window}."
    return header + "\n\n" + _render_messages(stored[:limit], timed=True)


def _message_record(message: dict) -> dict:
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
        "created_utc": us_social_store.parse_published_timestamp(created),
        "created_at": created if isinstance(created, str) else "",
        "user": username if isinstance(username, str) else "?",
        "sentiment": sentiment if isinstance(sentiment, str) else None,
        "body": body if isinstance(body, str) else "",
    }


def _render_messages(messages: list[dict], *, timed: bool = False) -> str:
    lines: list[str] = []
    bullish = bearish = unlabeled = 0
    for message in messages:
        created = message["published_at"] if timed else message["created_at"]
        user = message.get("user", "?")
        sentiment = message.get("sentiment")
        body = message["body"].replace("\n", " ").strip()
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


def _stocktwits_symbol(ticker: str) -> str:
    """Map a crypto pair to StockTwits' ``<BASE>.X`` convention (upstream #1113).

    StockTwits lists crypto as ``BTC.X`` (Yahoo's ``BTC-USD`` form 404s), so any
    crypto symbol resolves to its base plus ``.X``; other symbols pass through
    upper-cased, which keeps dashed class shares such as ``BRK-B`` intact.
    """

    base = crypto_base(ticker)
    return f"{base}.X" if base else ticker.strip().upper()


def _fetch_payload_via_curl_cffi(url: str, timeout: float) -> dict[str, Any]:
    from curl_cffi import requests as curl_requests

    response = curl_requests.get(
        url,
        headers=_REQUEST_HEADERS,
        impersonate=_CURL_CFFI_IMPERSONATE,
        timeout=timeout,
    )
    if response.status_code >= 400:
        raise StocktwitsHTTPError(response.status_code)
    payload = response.json()
    if not isinstance(payload, dict):
        raise ValueError("unexpected payload type")
    return payload


def _fetch_payload_via_urllib(url: str, timeout: float) -> dict[str, Any]:
    req = Request(url, headers=_REQUEST_HEADERS)
    try:
        with urlopen(req, timeout=timeout) as resp:
            payload = json.loads(resp.read())
    except HTTPError as exc:
        # Must stay ahead of the OSError clause: HTTPError ⊂ URLError ⊂ OSError,
        # and only this branch preserves the 403/503 -> StocktwitsHTTPError map.
        raise StocktwitsHTTPError(exc.code) from exc
    except (OSError, http.client.HTTPException, json.JSONDecodeError) as exc:
        # OSError covers URLError/TimeoutError/connection resets; HTTPException
        # covers chunked-transfer errors (IncompleteRead/BadStatusLine, #1024).
        raise RuntimeError(type(exc).__name__) from exc
    if not isinstance(payload, dict):
        raise ValueError("unexpected payload type")
    return payload


def _format_stocktwits_fetch_error(exc: Exception) -> str:
    if isinstance(exc, StocktwitsHTTPError) and exc.code == 403:
        return (
            "<stocktwits unavailable: public StockTwits stream is currently "
            "protected by Cloudflare for this network path>"
        )
    if isinstance(exc, StocktwitsHTTPError):
        return f"<stocktwits unavailable: HTTP {exc.code}>"
    return f"<stocktwits unavailable: {type(exc).__name__}>"
