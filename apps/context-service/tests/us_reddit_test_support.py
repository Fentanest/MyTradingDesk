"""Shared fixtures for the RSS-first Reddit adapter tests.

Every helper here keeps the adapter off the network: ``urlopen`` and
``time.sleep`` are patched so the tests are deterministic and instant.
"""

from __future__ import annotations

from typing import Any
from urllib.error import HTTPError

from service.providers.adapters import us_reddit

SAMPLE_ATOM = """<?xml version="1.0" encoding="UTF-8"?>
<feed xmlns="http://www.w3.org/2005/Atom">
  <entry>
    <title>NVDA earnings beat, stock pops</title>
    <published>2026-05-20T14:30:00+00:00</published>
    <content type="html">&lt;!-- SC_OFF --&gt;&lt;div class="md"&gt;&lt;p&gt;Great &lt;b&gt;quarter&lt;/b&gt; for NVDA&amp;#39;s datacenter unit.&lt;/p&gt;&lt;/div&gt;&lt;!-- SC_ON --&gt;</content>
  </entry>
  <entry>
    <title>Is NVDA overvalued?</title>
    <published>2026-05-19T09:00:00Z</published>
    <content type="html">&lt;p&gt;Forward P/E discussion&lt;/p&gt;</content>
  </entry>
</feed>
"""

SAMPLE_JSON_SEARCH = {
    "data": {
        "children": [
            {
                "kind": "t3",
                "data": {
                    "title": "NVDA earnings beat, stock pops",
                    "score": 1234,
                    "num_comments": 56,
                    "created_utc": 1_779_000_000.0,
                    "selftext": "Great quarter.",
                },
            }
        ]
    }
}


class _Response:
    """Minimal context-manager stand-in for an ``urlopen`` result."""

    def __init__(self, read_fn):
        self._read_fn = read_fn

    def __enter__(self) -> _Response:
        return self

    def __exit__(self, *args) -> bool:
        return False

    def read(self) -> bytes:
        return self._read_fn()


def atom_response() -> _Response:
    return _Response(lambda: SAMPLE_ATOM.encode("utf-8"))


def bytes_response(body: bytes) -> _Response:
    return _Response(lambda: body)


def json_response(payload: Any = None) -> _Response:
    import json as _json

    data = SAMPLE_JSON_SEARCH if payload is None else payload
    return _Response(lambda: _json.dumps(data).encode("utf-8"))


def raising_response(exc: Exception) -> _Response:
    """A response whose ``read()`` blows up — models mid-transfer failures."""

    def _read() -> bytes:
        raise exc

    return _Response(_read)


def http_error(code: int, retry_after: str | None = None) -> HTTPError:
    headers = {"Retry-After": retry_after} if retry_after is not None else {}
    return HTTPError("https://www.reddit.com/", code, "error", headers, None)


def patch_urlopen(monkeypatch, *results) -> list[str]:
    """Patch the adapter's ``urlopen`` to serve ``results`` in order.

    Exception instances are raised instead of returned. Once the queue is
    exhausted the last entry is reused, so "everything fails" scenarios need a
    single entry. Returns the list every requested URL is appended to.
    """
    us_reddit._combined_cache.clear()
    urls: list[str] = []
    pending = list(results)

    def fake_urlopen(req, timeout=None):
        urls.append(req.full_url)
        result = pending.pop(0) if len(pending) > 1 else pending[0]
        if isinstance(result, Exception):
            raise result
        return result

    monkeypatch.setattr(us_reddit, "urlopen", fake_urlopen)
    return urls


def record_sleeps(monkeypatch) -> list[float]:
    """Neutralise the backoff / pacing sleeps and record what was requested."""
    slept: list[float] = []
    monkeypatch.setattr(us_reddit.time, "sleep", slept.append)
    return slept


def rss_post(**overrides) -> dict:
    """A post as the RSS path produces it: no score / comment counts."""
    post = {
        "title": "NVDA pops",
        "score": None,
        "num_comments": None,
        "created_utc": us_reddit._iso_to_timestamp("2026-05-20T14:30:00Z"),
        "selftext": "great quarter",
        "source": "rss",
    }
    post.update(overrides)
    return post


def json_post(**overrides) -> dict:
    """A post as the (opt-in) JSON path produces it: metrics present, no tag."""
    post = {
        "title": "NVDA pops",
        "score": 1234,
        "num_comments": 56,
        "created_utc": us_reddit._iso_to_timestamp("2026-05-20T14:30:00Z"),
        "selftext": "",
    }
    post.update(overrides)
    return post


def render_posts(monkeypatch, posts: list[dict], ticker: str = "NVDA") -> str:
    """Run the formatter over ``posts`` without any fetching."""
    page = us_reddit._SearchPage({"stocks": posts}, True, us_reddit._clock.et_now())
    monkeypatch.setattr(us_reddit, "_fetch_combined_rss", lambda *args, **kwargs: page)
    return us_reddit.fetch_reddit_posts(
        ticker, subreddits=("stocks",), inter_request_delay=0, access_mode="rss"
    )
