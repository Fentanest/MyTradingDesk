"""Reddit ticker search with explicit browser, official OAuth, and RSS modes."""

from __future__ import annotations

import hashlib
import html
import http.client
import json
import logging
import math
import os
import re
import threading
import time
import xml.etree.ElementTree as ET
from collections import deque
from collections.abc import Callable, Iterable
from dataclasses import dataclass
from datetime import UTC, date, datetime, timedelta
from email.utils import parsedate_to_datetime
from typing import Any
from urllib.error import HTTPError
from urllib.parse import quote, urlencode
from urllib.request import Request, urlopen

import requests

from ...scope_profiles import parse_nonnegative_int
from . import _clock, us_social_store
from .us_symbols import crypto_base

logger = logging.getLogger(__name__)

_RSS = "https://www.reddit.com/r/{sub}/search.rss?{qs}"
_API = "https://www.reddit.com/r/{sub}/search.json?{qs}"
_FALLBACK_API = "https://www.reddit.com/search.json?{qs}"
_OAUTH_SEARCH = "https://oauth.reddit.com/r/{sub}/search?{qs}"
_OAUTH_TOKEN = "https://www.reddit.com/api/v1/access_token"
_UA = "mytradingdesk-context-service/0.1 (+https://github.com/TauricResearch/TradingAgents)"
_BROWSER_HEADERS = {
    "Accept": "application/json,text/plain,*/*",
    "Accept-Language": "en-US,en;q=0.9",
    "Referer": "https://www.reddit.com/",
}
_ATOM_NS = {"atom": "http://www.w3.org/2005/Atom"}
_RETRY_AFTER_CAP_SECONDS = 30.0
_DEFAULT_BACKOFF_SECONDS = 5.0
_BODY_EXCERPT_LIMIT = 240
_REDDIT_SEARCH_WINDOW = timedelta(days=7)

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
    return us_social_store.parse_published_timestamp(iso_str)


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
    return {
        "record_id": entry.findtext("atom:id", namespaces=_ATOM_NS, default="").removeprefix("t3_"),
        "title": entry.findtext("atom:title", namespaces=_ATOM_NS, default=""),
        "score": None,
        "num_comments": None,
        "created_utc": _iso_to_timestamp(entry.findtext("atom:published", namespaces=_ATOM_NS)),
        "selftext": _strip_html(entry.findtext("atom:content", namespaces=_ATOM_NS, default="")),
        "source": "rss",
    }


_CACHE_TTL_SECONDS = 1200.0
_EMPTY_CACHE_TTL_SECONDS = 120.0


@dataclass(frozen=True)
class _SearchPage:
    posts: dict[str, list[dict]]
    exhausted: bool
    observed_at: datetime

    def covers(self, day: date, lower: float) -> bool:
        return (
            self.exhausted
            and self.observed_at.date() >= day
            and (self.observed_at - _REDDIT_SEARCH_WINDOW).timestamp() <= lower
            and all(
                post["created_utc"] is not None
                for posts in self.posts.values()
                for post in posts
            )
        )


_combined_cache: dict[tuple, tuple[float, _SearchPage]] = {}
_combined_lock = threading.Lock()
_request_times: deque[float] = deque()
_last_search_at: float | None = None
_cooldown_until = 0.0
_cooldown_reason = ""
_official_token: tuple[str, str, float] | None = None


class _RedditFetchError(ValueError):
    def __init__(
        self, reason: str, *, status: int | None = None, blocked: bool = False,
        retry_after: str | None = None,
    ):
        super().__init__(reason)
        self.status = status
        self.blocked = blocked
        self.retry_after = retry_after


def _response_error(status: int, retry_after: str | None) -> _RedditFetchError:
    classification = {403: " (request blocked)", 429: " (rate limited)"}.get(status, "")
    return _RedditFetchError(
        f"HTTP {status}{classification}",
        status=status,
        blocked=status in (403, 429),
        retry_after=retry_after,
    )


def _cooldown_seconds(retry_after: str | None) -> float:
    seconds = 0.0
    if retry_after:
        try:
            seconds = float(retry_after)
        except ValueError:
            try:
                retry_at = parsedate_to_datetime(retry_after)
                if retry_at.tzinfo is None:
                    retry_at = retry_at.replace(tzinfo=UTC)
                seconds = (retry_at - datetime.now(UTC)).total_seconds()
            except (TypeError, ValueError, OverflowError):
                pass
    return max(_EMPTY_CACHE_TTL_SECONDS, min(seconds, 300.0)) if math.isfinite(seconds) else _EMPTY_CACHE_TTL_SECONDS


def _reddit_request(
    send: Callable[[float], Any], timeout: float, interval: float, *, search: bool = True
) -> Any:
    """Reserve a request with the caller holding the combined fetch lock."""
    global _last_search_at, _cooldown_until, _cooldown_reason
    now = time.monotonic()
    if now < _cooldown_until:
        raise _RedditFetchError(f"{_cooldown_reason} (cooldown active)")
    hour_limit = parse_nonnegative_int(os.getenv("CONTEXT_SERVICE_REDDIT_MAX_REQUESTS_PER_HOUR"), 30)
    while _request_times and now - _request_times[0] >= 3600:
        _request_times.popleft()
    if len(_request_times) >= hour_limit:
        raise _RedditFetchError("hourly Reddit rate budget exhausted")

    if search and _last_search_at is not None:
        wait = _last_search_at + interval - now
        if wait >= timeout:
            raise _RedditFetchError("minimum Reddit request interval exceeds the wait budget")
        if wait > 0:
            time.sleep(wait)
            now = time.monotonic()
    _request_times.append(now)
    if search:
        _last_search_at = now
    try:
        return send(timeout)
    except _RedditFetchError as exc:
        if exc.blocked:
            _cooldown_until = time.monotonic() + _cooldown_seconds(exc.retry_after)
            _cooldown_reason = str(exc)
        raise


def _fetch_combined_rss(
    ticker: str, subs: tuple[str, ...], page_limit: int, timeout: float
) -> _SearchPage:
    qs = _search_qs(ticker, page_limit)
    url = _RSS.format(sub=quote("+".join(subs), safe="+"), qs=qs)
    try:
        with urlopen(Request(url, headers={"User-Agent": _UA}), timeout=timeout) as response:
            body = response.read()
        root = ET.fromstring(body)
    except HTTPError as exc:
        raise _response_error(exc.code, exc.headers.get("Retry-After") if exc.headers else None) from None
    except (OSError, http.client.HTTPException):
        raise _RedditFetchError("feed request failed") from None
    except ET.ParseError:
        if b"prove your humanity" in body.lower() or b"<html" in body.lower():
            raise _RedditFetchError("Reddit returned an HTML challenge", blocked=True) from None
        raise _RedditFetchError("feed request failed") from None

    if root.tag != "{http://www.w3.org/2005/Atom}feed":
        if root.tag.rsplit("}", 1)[-1].lower() == "html":
            raise _RedditFetchError("Reddit returned an HTML challenge", blocked=True)
        raise _RedditFetchError("feed request failed")

    wanted = {sub.lower(): sub for sub in subs}
    grouped: dict[str, list[dict]] = {sub: [] for sub in subs}
    entries = root.findall("atom:entry", _ATOM_NS)
    for entry in entries:
        category = entry.find("atom:category", _ATOM_NS)
        term = category.get("term", "") if category is not None else ""
        sub = wanted.get(term.strip().lower())
        if sub:
            grouped[sub].append(_entry_to_post(entry))
    exhausted = len(entries) < page_limit and root.find("atom:link[@rel='next']", _ATOM_NS) is None
    return _SearchPage(grouped, exhausted, _clock.et_now().astimezone(UTC))


def _json_response(response: Any) -> dict:
    if response.status_code != 200:
        raise _response_error(response.status_code, response.headers.get("Retry-After"))
    content_type = response.headers.get("Content-Type", "").lower()
    if "text/html" in content_type or response.content.lstrip().startswith(b"<"):
        raise _RedditFetchError(
            "Reddit returned an HTML challenge", blocked=True,
            retry_after=response.headers.get("Retry-After"),
        )
    try:
        payload = response.json()
    except ValueError:
        raise _RedditFetchError(
            "Reddit returned a non-JSON response", blocked=True,
            retry_after=response.headers.get("Retry-After"),
        ) from None
    if not isinstance(payload, dict):
        raise _RedditFetchError("unexpected Reddit JSON payload")
    return payload


def _fetch_browser_json_via_curl_cffi(url: str, timeout: float) -> dict:
    from curl_cffi import requests as curl_requests

    try:
        response = curl_requests.get(
            url, headers=_BROWSER_HEADERS, impersonate="chrome136", timeout=timeout,
            allow_redirects=False,
        )
    except (OSError, curl_requests.RequestsError):
        raise _RedditFetchError("browser request failed") from None
    return _json_response(response)


def _official_json(method: str, url: str, timeout: float, **kwargs: Any) -> dict:
    try:
        with requests.Session() as session:
            # Requests can otherwise replace the Bearer header with netrc auth.
            session.trust_env = False
            response = session.request(method, url, timeout=timeout, allow_redirects=False, **kwargs)
    except (OSError, requests.RequestException, ValueError):
        raise _RedditFetchError("official Reddit API request failed") from None
    return _json_response(response)


def _official_access_token(
    credentials: tuple[str, str, str], identity: str, timeout: float, interval: float
) -> str:
    global _official_token
    if _official_token and _official_token[0] == identity and time.monotonic() < _official_token[2]:
        return _official_token[1]

    client_id, secret, agent = credentials
    started = time.monotonic()
    payload = _reddit_request(
        lambda seconds: _official_json(
            "POST", _OAUTH_TOKEN, seconds, auth=(client_id, secret),
            data={"grant_type": "client_credentials"}, headers={"User-Agent": agent},
        ),
        timeout, interval, search=False,
    )
    token = payload.get("access_token")
    expires_in = payload.get("expires_in")
    if (
        not isinstance(token, str) or not token or any(char.isspace() for char in token)
        or type(expires_in) not in (int, float) or not 0 < expires_in < float("inf")
    ):
        raise _RedditFetchError("invalid official Reddit OAuth token response")
    _official_token = (identity, token, started + max(0.0, expires_in - 60.0))
    return token


def _group_json_posts(payload: dict, subs: tuple[str, ...], mode: str, page_limit: int) -> _SearchPage:
    data = payload.get("data")
    children = data.get("children") if isinstance(data, dict) else None
    if not isinstance(children, list):
        raise _RedditFetchError("unexpected Reddit search listing")

    wanted = {sub.lower(): sub for sub in subs}
    grouped: dict[str, list[dict]] = {sub: [] for sub in subs}
    for child in children:
        post = child.get("data") if isinstance(child, dict) else None
        if not isinstance(post, dict) or not isinstance(post.get("subreddit"), str):
            continue
        sub = wanted.get(post["subreddit"].lower())
        if sub is None:
            continue
        post_id = post.get("id") or post.get("name")
        grouped[sub].append({
            "record_id": post_id.removeprefix("t3_") if isinstance(post_id, str) else "",
            "created_utc": us_social_store.publication_epoch(post.get("created_utc")),
            "title": post["title"] if isinstance(post.get("title"), str) else "",
            "selftext": post["selftext"] if isinstance(post.get("selftext"), str) else "",
            "score": post["score"] if type(post.get("score")) is int else None,
            "num_comments": post["num_comments"] if type(post.get("num_comments")) is int else None,
            "collection_mode": mode,
        })
    exhausted = len(children) < page_limit and not data.get("after")
    return _SearchPage(grouped, exhausted, _clock.et_now().astimezone(UTC))


def _minimum_search_interval(delay: float) -> float:
    default = 15.0
    try:
        configured = float(os.getenv("CONTEXT_SERVICE_REDDIT_MIN_INTERVAL_SECONDS", ""))
    except ValueError:
        configured = default
    return max(0.0, delay, configured if math.isfinite(configured) else default)


def _fetch_live(
    symbol: str, subs: tuple[str, ...], limit: int, timeout: float, delay: float, mode: str
) -> _SearchPage:
    global _official_token
    credentials = None
    identity = ""
    if mode == "official":
        client_id = os.getenv("REDDIT_CLIENT_ID", "").strip()
        secret = os.getenv("REDDIT_CLIENT_SECRET", "").strip()
        agent = os.getenv("REDDIT_USER_AGENT", "").strip() or _UA
        if not client_id or not secret:
            raise _RedditFetchError("official Reddit API credentials not configured")
        credentials = (client_id, secret, agent)
        identity = hashlib.sha256(json.dumps(credentials).encode()).hexdigest()

    key = (mode, identity, symbol, subs, limit)
    if not _combined_lock.acquire(timeout=max(0.0, timeout)):
        raise _RedditFetchError("another Reddit request is in progress")
    try:
        cached = _combined_cache.get(key)
        if cached:
            cached_at, page = cached
            ttl = _CACHE_TTL_SECONDS if any(page.posts.values()) else _EMPTY_CACHE_TTL_SECONDS
            if time.monotonic() - cached_at < ttl:
                return page

        interval = _minimum_search_interval(delay)
        page_limit = min(100, limit * len(subs) * 3)
        if mode == "rss":
            page = _reddit_request(
                lambda seconds: _fetch_combined_rss(symbol, subs, page_limit, seconds), timeout, interval,
            )
        else:
            qs = _search_qs(symbol, page_limit, raw_json=True)
            combined_subs = quote("+".join(subs), safe="+")
            if credentials:
                token = _official_access_token(credentials, identity, timeout, interval)
                url = _OAUTH_SEARCH.format(sub=combined_subs, qs=qs)
                try:
                    payload = _reddit_request(
                        lambda seconds: _official_json(
                            "GET", url, seconds, headers={
                                "Authorization": f"Bearer {token}",
                                "User-Agent": credentials[2],
                            },
                        ),
                        timeout, interval,
                    )
                except _RedditFetchError as exc:
                    if exc.status == 401:
                        _official_token = None
                    raise
            else:
                url = _API.format(sub=combined_subs, qs=qs)
                payload = _reddit_request(
                    lambda seconds: _fetch_browser_json_via_curl_cffi(url, seconds), timeout, interval,
                )
            page = _group_json_posts(payload, subs, mode, page_limit)
        _combined_cache[key] = (time.monotonic(), page)
        while len(_combined_cache) > 256:
            _combined_cache.pop(next(iter(_combined_cache)))
        return page
    finally:
        _combined_lock.release()


def _reset_request_state() -> None:
    global _last_search_at, _cooldown_until, _cooldown_reason, _official_token
    with _combined_lock:
        _combined_cache.clear()
        _request_times.clear()
        _last_search_at = None
        _cooldown_until = 0.0
        _cooldown_reason = ""
        _official_token = None


def _fetch_subreddit_json(
    ticker: str,
    sub: str,
    limit: int,
    timeout: float,
) -> list[dict]:
    """Legacy single-subreddit lookup, independent of the configured modes.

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
    try:
        page = _fetch_live(ticker, tuple(subs), limit, timeout, 0.0, "rss")
        return page.posts.get(sub, [])[:limit]
    except _RedditFetchError:
        return []


def fetch_reddit_posts(
    ticker: str,
    subreddits: Iterable[str] = DEFAULT_SUBREDDITS,
    limit_per_sub: int = 5,
    timeout: float = 10.0,
    inter_request_delay: float = 1.0,
    *,
    analysis_date: str | date | None = None,
    look_back_days: int | None = None,
    access_mode: str | None = None,
) -> str:
    symbol = (crypto_base(ticker) or ticker).upper().strip()
    mode = access_mode
    if mode is None:
        mode = os.getenv("CONTEXT_SERVICE_REDDIT_ACCESS_MODE", "").strip() or "browser"
    mode = mode.strip().lower()
    if mode not in {"browser", "official", "rss"}:
        return f"<Reddit unavailable for {symbol}: invalid Reddit access mode>"

    subs = tuple(subreddits)
    day = date.fromisoformat(analysis_date) if isinstance(analysis_date, str) else analysis_date
    today = _clock.et_now().date()
    page = None
    live_error = None
    if subs and (day is None or day >= today - timedelta(days=us_social_store.DEFAULT_SOCIAL_LOOKBACK_DAYS)):
        try:
            page = _fetch_live(symbol, subs, limit_per_sub, timeout, inter_request_delay, mode)
        except _RedditFetchError as exc:
            live_error = str(exc)
        else:
            us_social_store.append_records("reddit", symbol, [
                {**post, "subreddit": sub.lower(), "collection_mode": mode}
                for sub, posts in page.posts.items()
                for post in posts
            ])

    if day is None:
        if live_error:
            return f"<Reddit unavailable for {symbol}: {live_error}>"
        return _render_posts(symbol, subs, page.posts if page else {}, limit_per_sub, "the past 7 days")

    start, lower, upper = us_social_store.publication_window("reddit", day, look_back_days)
    window = f"{start} through {day} UTC"
    stored = us_social_store.read_window("reddit", symbol, lower, upper)
    grouped = {sub: [] for sub in subs}
    wanted = {sub.lower(): sub for sub in subs}
    for post in stored:
        sub = wanted.get(post.get("subreddit"))
        if sub:
            grouped[sub].append(post)
    if not any(grouped.values()):
        if day >= today and page is not None and page.covers(day, lower):
            return _render_posts(symbol, subs, grouped, limit_per_sub, window)
        reason = live_error or "no observations stored for this window"
        return f"<Reddit unavailable for {symbol}: {reason} ({window})>"

    header = f"Reddit publication window: {window}"
    if live_error and day >= today:
        header = f"Reddit live collection failed ({live_error}). Showing locally stored posts for {window}."
    return header + "\n\n" + _render_posts(symbol, subs, grouped, limit_per_sub, window, timed=True)


def _render_posts(
    symbol: str,
    subs: tuple[str, ...],
    grouped: dict[str, list[dict]],
    limit: int,
    period: str,
    *,
    timed: bool = False,
) -> str:
    blocks: list[str] = []
    total_posts = 0
    for sub in subs:
        posts = grouped.get(sub, [])[:limit]
        total_posts += len(posts)
        if not posts:
            blocks.append(f"r/{sub}: <no posts found mentioning {symbol} in {period}>")
            continue

        via_rss = any(post.get("collection_mode", post.get("source")) == "rss" for post in posts)
        header = f"r/{sub} — {len(posts)} recent posts mentioning {symbol}"
        header += " (via RSS feed; scores/comments unavailable):" if via_rss else ":"
        lines = [header]
        for post in posts:
            title = (post.get("title") or "").replace("\n", " ").strip()
            score = post.get("score")
            comments = post.get("num_comments")
            created = post.get("created_utc")
            meta = post["published_at"] if timed else (
                time.strftime("%Y-%m-%d", time.gmtime(created)) if created is not None else "?"
            )
            if score is not None and comments is not None:
                meta += f" · {score:>4}↑ · {comments:>3}c"
            body = (post.get("selftext") or "").replace("\n", " ").strip()
            if len(body) > _BODY_EXCERPT_LIMIT:
                body = body[:_BODY_EXCERPT_LIMIT] + "…"
            lines.append(f"  [{meta}] {title}" + (f"\n    body excerpt: {body}" if body else ""))
        blocks.append("\n".join(lines))

    if total_posts == 0:
        return (
            f"<no Reddit posts found mentioning {symbol} across "
            f"{', '.join(f'r/{sub}' for sub in subs)} in {period}>"
        )
    return "\n\n".join(blocks)
