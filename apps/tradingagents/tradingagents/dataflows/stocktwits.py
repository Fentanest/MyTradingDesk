"""StockTwits symbol-stream fetcher.

Stocktwits' public symbol stream still lives on ``api.stocktwits.com``, but
plain ``curl``/``urllib`` requests can be challenged by Cloudflare depending on
the network path. When available, we therefore impersonate a real Chrome client
via ``curl_cffi`` first and only fall back to the standard library fetcher if
that browser-style request path is unavailable.
"""

from __future__ import annotations

import http.client
import json
import logging
from datetime import datetime
from typing import Any
from urllib.error import HTTPError
from urllib.request import Request, urlopen

from mtd_shared.us_stocktwits_core import (
    StocktwitsHTTPError,
    filter_stocktwits_messages_window,
    format_stocktwits_fetch_error,
    render_stocktwits_messages,
    stocktwits_message_body,
    stocktwits_message_created_at,
    stocktwits_symbol,
)

from .date_window import coverage_gap
from .symbol_utils import crypto_base

logger = logging.getLogger(__name__)

_PUBLIC_STREAM_URL = "https://api.stocktwits.com/api/2/streams/symbol/{ticker}.json"
_UA = (
    "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 "
    "(KHTML, like Gecko) Chrome/136.0.0.0 Safari/537.36 "
    "tradingagents/0.2"
)
_REQUEST_HEADERS = {
    "User-Agent": _UA,
    "Accept": "application/json,text/plain,*/*",
    "Referer": "https://stocktwits.com/",
    "Origin": "https://stocktwits.com",
    "Accept-Language": "en-US,en;q=0.9,ko;q=0.8",
}
_CURL_CFFI_IMPERSONATE = "chrome136"


def _created_at(message) -> datetime | None:
    """Parse a message's ISO 8601 ``created_at``; None when missing or malformed."""
    return stocktwits_message_created_at(message)


def _body(message) -> str:
    """The message text; the API serves it HTML-escaped (``&amp;``, ``&#39;``)."""
    return stocktwits_message_body(message)


def _within_window(messages, start_date, end_date):
    """Trim messages to the requested half-open analysis date window."""
    return filter_stocktwits_messages_window(
        messages,
        start_date,
        end_date,
        created_at=_created_at,
    )


def fetch_stocktwits_payload(ticker: str, timeout: float = 10.0) -> dict[str, Any]:
    """Fetch raw StockTwits JSON for ``ticker``.

    ``curl_cffi`` is tried first because it can successfully mimic a browser on
    paths where stocktwits' Cloudflare policy blocks generic server-side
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


def _stocktwits_symbol(ticker: str) -> str:
    """Map a crypto pair to StockTwits' ``<BASE>.X`` convention.

    StockTwits lists crypto as ``BTC.X`` (Yahoo's ``BTC-USD`` form 404s), so any
    crypto symbol resolves to its base plus ``.X``; other symbols pass through
    upper-cased.
    """
    return stocktwits_symbol(ticker, crypto_base=crypto_base)


def fetch_stocktwits_messages(
    ticker: str,
    limit: int = 30,
    timeout: float = 10.0,
    start_date: str | None = None,
    end_date: str | None = None,
) -> str:
    """Fetch messages, optionally trimmed to a historical analysis window."""

    try:
        data = fetch_stocktwits_payload(ticker, timeout=timeout)
    except Exception as exc:
        return _format_stocktwits_fetch_error(exc)

    fetched = data.get("messages", []) if isinstance(data, dict) else []
    messages = _within_window(fetched, start_date, end_date)
    if not messages:
        if start_date and end_date:
            gap = coverage_gap(
                (_created_at(m) for m in fetched), start_date, end_date,
                "StockTwits", f"messages about ${ticker.upper()}",
            )
            return gap or (
                f"<no StockTwits messages for ${ticker.upper()} within "
                f"{start_date}..{end_date}>"
            )
        return f"<no StockTwits messages found for ${ticker.upper()}>"

    return render_stocktwits_messages(messages[:limit], raw=True)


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
        raise StocktwitsHTTPError(exc.code) from exc
    except (OSError, http.client.HTTPException, json.JSONDecodeError) as exc:
        # OSError covers URLError/TimeoutError/connection resets; HTTPException
        # covers chunked-transfer errors (IncompleteRead/BadStatusLine, #1024).
        raise RuntimeError(type(exc).__name__) from exc
    if not isinstance(payload, dict):
        raise ValueError("unexpected payload type")
    return payload


def _format_stocktwits_fetch_error(exc: Exception) -> str:
    return format_stocktwits_fetch_error(exc, stream_name="Stocktwits")
