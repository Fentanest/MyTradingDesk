"""StockTwits symbol-stream fetcher.

Mirror of ``apps/tradingagents/tradingagents/dataflows/stocktwits.py``; the two
services run in separate containers and share no package, so keep behaviour in
sync when either side changes. The curl_cffi first stage, ``StocktwitsHTTPError``
and ``_format_stocktwits_fetch_error`` are local to this service: the public
symbol stream on ``api.stocktwits.com`` can be challenged by Cloudflare
depending on the network path, so we impersonate a real Chrome client first and
only fall back to the standard library fetcher.
"""

from __future__ import annotations

import http.client
import json
import logging
from typing import Any
from urllib.error import HTTPError
from urllib.request import Request, urlopen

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


def fetch_stocktwits_messages(ticker: str, limit: int = 30, timeout: float = 10.0) -> str:
    try:
        data = fetch_stocktwits_payload(ticker, timeout=timeout)
    except Exception as exc:
        return _format_stocktwits_fetch_error(exc)

    messages = data.get("messages", []) if isinstance(data, dict) else []
    if not messages:
        return f"<no StockTwits messages found for ${ticker.upper()}>"

    lines: list[str] = []
    bullish = bearish = unlabeled = 0
    for message in messages[:limit]:
        created = message.get("created_at", "")
        user = (message.get("user") or {}).get("username", "?")
        entities = message.get("entities") or {}
        sentiment_obj = entities.get("sentiment") or {}
        sentiment = sentiment_obj.get("basic") if isinstance(sentiment_obj, dict) else None
        body = (message.get("body") or "").replace("\n", " ").strip()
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
