"""Reddit search fetcher for ticker-specific discussion posts.

Twin of ``apps/tradingagents/tradingagents/dataflows/reddit.py``: the analysts
in this fork bind no live tools and read only the bundles built here, so this
copy is the one that actually shapes the sentiment report — keep the two in
sync whenever either side changes.

Default path is Reddit's public Atom/RSS search feed
(``reddit.com/r/{sub}/search.rss``). The richer JSON search endpoints
(``/search.json``) are reliably WAF-blocked (``HTTP 403``) for public clients
(upstream issue #862), so they are kept (``_fetch_subreddit_json``) but are no
longer the default: every JSON attempt cost a request against Reddit's per-IP
rate limit and then fell through anyway, which is what tripped ``429`` on the
retry path. On a 429 we back off once (honouring ``Retry-After``).

The JSON first stage also moved host: this adapter used to call the legacy
``api.reddit.com/r/{sub}/search``, which was measured returning ``403 Blocked``
here just like ``www.reddit.com/.../search.json``. Both are dead for public
clients, so the dormant path now matches the TradingAgents twin rather than
keeping a second equally-blocked URL to diverge on.

RSS carries no score / comment counts, so those posts are marked and the
formatter omits the metrics rather than printing fake zeros.

Measured limitation (2026-07-27, this host): Reddit's public RSS search meters
a *budget per IP window*, not a minimum interval. A single request after a rest
returns 200, but three subreddits in one bundle build get ``429`` on the 2nd
and 3rd regardless of spacing — 2s, 5s and 10s gaps all 429, and no
``Retry-After`` header is sent. So ``inter_request_delay`` cannot buy full
coverage; it only avoids burst penalties. Partial coverage is expected and each
blocked subreddit degrades to its own placeholder line. Lifting this needs an
OAuth app-only token or spreading subreddits across runs (see the
"TradingAgents 0.3.1 후속" section of ``docs/backlog.md``).

No API key required. Returns formatted plaintext blocks ready for prompt
injection and degrades gracefully — returns a placeholder string rather than
raising, so callers never special-case missing data.
"""

from __future__ import annotations

import html
import http.client
import json
import logging
import re
import threading
import time
import xml.etree.ElementTree as ET
from datetime import datetime
from typing import Any, Iterable
from urllib.error import HTTPError
from urllib.parse import urlencode
from urllib.request import Request, urlopen

from .us_symbols import crypto_base

logger = logging.getLogger(__name__)

_RSS = "https://www.reddit.com/r/{sub}/search.rss?{qs}"
_API = "https://www.reddit.com/r/{sub}/search.json?{qs}"
_FALLBACK_API = "https://www.reddit.com/search.json?{qs}"
# A descriptive, identified User-Agent (per Reddit's API etiquette). Reddit
# blocks generic/anonymous tokens like bare "Mozilla/5.0" or "curl/…" but
# serves this one on both endpoints; the RSS feed accepts it even when the
# JSON search endpoint 403s, so the browser-spoofing UA this adapter used to
# send is unnecessary.
_UA = "mytradingdesk-context-service/0.1 (+https://github.com/TauricResearch/TradingAgents)"
_ATOM_NS = {"atom": "http://www.w3.org/2005/Atom"}
_RETRY_AFTER_CAP_SECONDS = 30.0
_DEFAULT_BACKOFF_SECONDS = 5.0
_BODY_EXCERPT_LIMIT = 240

DEFAULT_SUBREDDITS = ("wallstreetbets", "stocks", "investing")


def _search_qs(ticker: str, limit: int, *, raw_json: bool = False) -> str:
    params: dict[str, Any] = {
        "q": ticker,
        "restrict_sr": "on",
        "sort": "new",
        "t": "week",  # last 7 days
        "limit": limit,
    }
    if raw_json:
        # Only meaningful on the JSON endpoints (asks Reddit not to HTML-escape
        # bodies); the Atom feed embeds escaped HTML regardless.
        params["raw_json"] = 1
    return urlencode(params)


def _global_search_qs(ticker: str, sub: str, limit: int) -> str:
    return urlencode(
        {
            "q": f"{ticker} subreddit:{sub}",
            "sort": "new",
            "t": "week",
            "limit": limit,
            "raw_json": 1,
        }
    )


def _iso_to_timestamp(iso_str: str | None) -> float | None:
    """Parse an Atom ``published`` timestamp to a UTC epoch, or None."""
    if not iso_str:
        return None
    try:
        normalized = iso_str[:-1] + "+00:00" if iso_str.endswith("Z") else iso_str
        return datetime.fromisoformat(normalized).timestamp()
    except (ValueError, TypeError):
        return None


def _strip_html(content: str) -> str:
    """Reduce the HTML body Reddit embeds in an Atom entry to plain text."""
    if not content:
        return ""
    # Reddit wraps the real selftext between SC_OFF / SC_ON markers.
    if "<!-- SC_OFF -->" in content and "<!-- SC_ON -->" in content:
        content = content.split("<!-- SC_OFF -->")[1].split("<!-- SC_ON -->")[0]
    text = re.sub(r"<[^>]+>", " ", content)
    return " ".join(html.unescape(text).split())


def _retry_after_seconds(exc: HTTPError) -> float | None:
    """Seconds to wait from a 429's ``Retry-After`` header, capped at 30s."""
    try:
        val = exc.headers.get("Retry-After") if getattr(exc, "headers", None) else None
        return min(float(val), _RETRY_AFTER_CAP_SECONDS) if val else None
    except (ValueError, TypeError, AttributeError):
        return None


def _load_payload(url: str, timeout: float) -> dict:
    req = Request(url, headers={"User-Agent": _UA, "Accept": "application/json"})
    with urlopen(req, timeout=timeout) as resp:
        payload = json.loads(resp.read())
    return payload if isinstance(payload, dict) else {}


def _fetch_subreddit_rss(
    ticker: str,
    sub: str,
    limit: int,
    timeout: float,
    _retry: bool = True,
) -> list[dict]:
    """Default path: parse the public Atom search feed for a subreddit.

    Carries no score / comment counts, so those fields are left None and the
    post is tagged ``source="rss"`` for honest display. On a 429 (Reddit's
    per-IP rate limit) we back off once — honouring ``Retry-After`` when
    present — before giving up, so a transient burst doesn't blank the feed.
    """
    url = _RSS.format(sub=sub, qs=_search_qs(ticker, limit))
    req = Request(url, headers={"User-Agent": _UA})
    try:
        with urlopen(req, timeout=timeout) as resp:
            root = ET.fromstring(resp.read())
    except HTTPError as exc:
        if exc.code == 429 and _retry:
            wait = _retry_after_seconds(exc) or _DEFAULT_BACKOFF_SECONDS
            logger.warning(
                "Reddit RSS 429 for r/%s · %s — backing off %.1fs then retrying once",
                sub,
                ticker,
                wait,
            )
            time.sleep(wait)
            return _fetch_subreddit_rss(ticker, sub, limit, timeout, _retry=False)
        logger.warning("Reddit RSS fetch failed for r/%s · %s: %s", sub, ticker, exc)
        return []
    except (OSError, http.client.HTTPException, ET.ParseError) as exc:
        # OSError covers URLError/TimeoutError/connection resets; HTTPException
        # covers chunked-transfer errors (IncompleteRead/BadStatusLine,
        # upstream issue #1024) which are NOT OSErrors and used to escape.
        logger.warning("Reddit RSS fetch failed for r/%s · %s: %s", sub, ticker, exc)
        return []

    return [_entry_to_post(entry) for entry in root.findall("atom:entry", _ATOM_NS)[:limit]]


def _entry_to_post(entry: ET.Element) -> dict:
    title_el = entry.find("atom:title", _ATOM_NS)
    published_el = entry.find("atom:published", _ATOM_NS)
    content_el = entry.find("atom:content", _ATOM_NS)
    return {
        "title": (title_el.text if title_el is not None else "") or "",
        "score": None,
        "num_comments": None,
        "created_utc": _iso_to_timestamp(published_el.text if published_el is not None else None),
        "selftext": _strip_html(content_el.text if content_el is not None else ""),
        "source": "rss",
    }


_CACHE_TTL_SECONDS = 1200.0
_EMPTY_CACHE_TTL_SECONDS = 120.0  # 응답은 왔지만 글이 없을 때는 짧게
_combined_cache: dict[tuple, tuple[float, dict[str, list[dict]]]] = {}
_combined_lock = threading.Lock()


def _fetch_combined_rss(
    ticker: str, subs: tuple[str, ...], limit_per_sub: int, timeout: float
) -> dict[str, list[dict]]:
    """한 번의 요청(``r/a+b+c/search.rss``)으로 세 서브레딧을 함께 가져온다(TradingAgents 트윈과 같은 형태).

    Reddit 공개 RSS 는 IP 당 요청 예산이 작아 서브레딧마다 따로 부르면(종목당 3건)
    두 번째부터 429 가 났다(2026-11-03 실측, 운영 수집 로그 연속 429 → 화면 0건).
    한 건이면 200 이고, 항목의 category 로
    서브레딧을 나눈다. 성공 결과는 20분 캐시하고 호출은 직렬화한다.
    """
    key = (ticker, subs, limit_per_sub)
    with _combined_lock:
        hit = _combined_cache.get(key)
        if hit and time.monotonic() - hit[0] < (
            _CACHE_TTL_SECONDS if any(hit[1].values()) else _EMPTY_CACHE_TTL_SECONDS
        ):
            return hit[1]
        qs = _search_qs(ticker, min(100, limit_per_sub * len(subs) * 3))
        url = _RSS.format(sub="+".join(subs), qs=qs)
        try:
            with urlopen(Request(url, headers={"User-Agent": _UA}), timeout=timeout) as resp:
                root = ET.fromstring(resp.read())
        except (OSError, http.client.HTTPException, ET.ParseError) as exc:
            logger.warning("Reddit combined RSS fetch failed for %s: %s", ticker, exc)
            # The per-subreddit formatter shares this request even on failure.
            # Otherwise each of its three iterations sends the same 429 again.
            _combined_cache[key] = (time.monotonic(), {})
            while len(_combined_cache) > 256:
                _combined_cache.pop(next(iter(_combined_cache)))
            return {}
        wanted = {sub.lower(): sub for sub in subs}
        grouped: dict[str, list[dict]] = {sub: [] for sub in subs}
        for entry in root.findall("atom:entry", _ATOM_NS):
            category = entry.find("atom:category", _ATOM_NS)
            sub = wanted.get(((category.get("term") if category is not None else "") or "").strip().lower())
            if sub and len(grouped[sub]) < limit_per_sub:
                grouped[sub].append(_entry_to_post(entry))
        _combined_cache[key] = (time.monotonic(), grouped)
        while len(_combined_cache) > 256:
            _combined_cache.pop(next(iter(_combined_cache)))
        return grouped


def _fetch_subreddit_json(
    ticker: str,
    sub: str,
    limit: int,
    timeout: float,
) -> list[dict]:
    """Richer JSON search path (carries score / comment counts).

    Reddit's WAF currently returns ``403 Blocked`` on these endpoints for
    non-OAuth clients (upstream issue #862), so this is NOT used by default —
    calling it on every request only doubled our volume against the per-IP rate
    limit and triggered 429s on the RSS fallback. Kept for the day the WAF
    relaxes or an OAuth token is wired in, including this fork's own global
    ``/search.json?q=<ticker> subreddit:<sub>`` second stage; degrades to RSS
    once both JSON attempts fail.
    """
    try:
        payload = _load_payload(
            _API.format(sub=sub, qs=_search_qs(ticker, limit, raw_json=True)), timeout
        )
    except (OSError, http.client.HTTPException, json.JSONDecodeError) as exc:
        logger.warning(
            "Primary Reddit JSON fetch failed for r/%s · %s: %s — trying global search.",
            sub,
            ticker,
            exc,
        )
        try:
            payload = _load_payload(
                _FALLBACK_API.format(qs=_global_search_qs(ticker, sub, limit)), timeout
            )
        except (OSError, http.client.HTTPException, json.JSONDecodeError) as fallback_exc:
            logger.warning(
                "Fallback Reddit JSON fetch failed for r/%s · %s: %s — falling back to RSS feed.",
                sub,
                ticker,
                fallback_exc,
            )
            return _fetch_subreddit_rss(ticker, sub, limit, timeout)
    children = (payload.get("data") or {}).get("children") or []
    return [child.get("data", {}) for child in children if isinstance(child, dict)]


def _fetch_subreddit(
    ticker: str,
    sub: str,
    limit: int,
    timeout: float,
) -> list[dict]:
    """Fetch one subreddit through the combined RSS search.

    기본 세 서브레딧은 한 번의 검색(``_fetch_combined_rss``)과 20분 캐시를 함께 쓴다 —
    서브레딧마다 따로 부르면 IP 예산 때문에 429 가 났다.
    """
    subs = DEFAULT_SUBREDDITS if sub in DEFAULT_SUBREDDITS else (sub,)
    return _fetch_combined_rss(ticker, tuple(subs), limit, timeout).get(sub, [])


def fetch_reddit_posts(
    ticker: str,
    subreddits: Iterable[str] = DEFAULT_SUBREDDITS,
    limit_per_sub: int = 5,
    timeout: float = 10.0,
    inter_request_delay: float = 1.0,
) -> str:
    """Fetch recent Reddit posts mentioning ``ticker`` across finance subreddits
    and return them as a formatted plaintext block.

    One combined RSS request covers the requested subreddits. The legacy
    ``inter_request_delay`` argument is retained for caller compatibility.
    """
    # Crypto reaches us as a Yahoo pair (BTC-USD); search Reddit for the base
    # ("BTC") so the query actually matches discussion instead of near-nothing.
    symbol = (crypto_base(ticker) or ticker).upper().strip()
    blocks: list[str] = []
    total_posts = 0
    subreddits = tuple(subreddits)
    grouped = _fetch_combined_rss(symbol, subreddits, limit_per_sub, timeout) if subreddits else {}
    if subreddits and not grouped:
        return f"<Reddit unavailable for {symbol}: feed request failed>"

    for sub in subreddits:
        posts = grouped.get(sub, [])
        total_posts += len(posts)
        if not posts:
            blocks.append(f"r/{sub}: <no posts found mentioning {symbol} in the past 7 days>")
            continue

        via_rss = any(post.get("source") == "rss" for post in posts)
        header = f"r/{sub} — {len(posts)} recent posts mentioning {symbol}"
        header += " (via RSS feed; scores/comments unavailable):" if via_rss else ":"
        lines = [header]
        for post in posts:
            title = (post.get("title") or "").replace("\n", " ").strip()
            score = post.get("score")
            comments = post.get("num_comments")
            created = post.get("created_utc")
            created_str = time.strftime("%Y-%m-%d", time.gmtime(created)) if created else "?"
            # Score / comment counts are absent on the RSS path — show them only
            # when present rather than printing fake zeros.
            meta = created_str
            if score is not None and comments is not None:
                meta += f" · {score:>4}↑ · {comments:>3}c"
            body = (post.get("selftext") or "").replace("\n", " ").strip()
            if len(body) > _BODY_EXCERPT_LIMIT:
                body = body[:_BODY_EXCERPT_LIMIT] + "…"
            lines.append(
                f"  [{meta}] {title}"
                + (f"\n    body excerpt: {body}" if body else "")
            )
        blocks.append("\n".join(lines))

    if total_posts == 0:
        return (
            f"<no Reddit posts found mentioning {symbol} across "
            f"{', '.join(f'r/{sub}' for sub in subreddits)} in the past 7 days>"
        )
    return "\n\n".join(blocks)
