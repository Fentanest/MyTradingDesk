from __future__ import annotations

from types import SimpleNamespace

import pytest
import requests
from curl_cffi import requests as curl_requests

from service.providers.adapters import us_reddit


def _response(status=200, payload=None, *, headers=None, content=b"{}"):
    return SimpleNamespace(
        status_code=status,
        headers=headers or {},
        content=content,
        json=lambda: payload,
    )


def _listing():
    return {
        "data": {
            "children": [{
                "data": {"id": "abc", "subreddit": "stocks", "title": "sample post", "created_utc": 1000},
            }],
        },
    }


@pytest.mark.parametrize("mode", [None, "", " "])
def test_default_browser_uses_one_combined_request_and_no_redirects(monkeypatch, mode):
    if mode is not None:
        monkeypatch.setenv("CONTEXT_SERVICE_REDDIT_ACCESS_MODE", mode)
    calls = []

    def get(url, **kwargs):
        calls.append((url, kwargs))
        return _response(payload=_listing())

    monkeypatch.setattr(curl_requests, "get", get)
    result = us_reddit.fetch_reddit_posts("NVDA", subreddits=("stocks", "investing"))
    assert "sample post" in result
    [(url, params)] = calls
    assert "/r/stocks+investing/search.json?" in url and "raw_json=1" in url
    assert params["impersonate"] == "chrome136"
    assert params["allow_redirects"] is False
    assert {"Accept", "Accept-Language", "Referer"} <= params["headers"].keys()


@pytest.mark.parametrize(
    ("response", "reason", "cooldown"),
    [
        (_response(403), "HTTP 403", 120),
        (_response(429, headers={"Retry-After": "600"}), "HTTP 429", 300),
        (_response(headers={"Content-Type": "text/html"}, content=b"Reddit - Prove your humanity"),
         "HTML challenge", 120),
    ],
)
def test_browser_block_stops_globally_and_respects_cooldown(monkeypatch, response, reason, cooldown):
    now = [1000.0]
    monkeypatch.setattr(us_reddit.time, "monotonic", lambda: now[0])
    calls = []

    def get(url, **kwargs):
        calls.append(url)
        return response if len(calls) == 1 else _response(payload=_listing())

    monkeypatch.setattr(curl_requests, "get", get)
    assert reason in us_reddit.fetch_reddit_posts("NVDA")
    now[0] += cooldown - 1
    assert "cooldown active" in us_reddit.fetch_reddit_posts("AAPL", access_mode="rss")
    assert len(calls) == 1
    now[0] += 1
    assert "sample post" in us_reddit.fetch_reddit_posts("MSFT")
    assert len(calls) == 2


def test_official_cold_start_token_cache_secret_handling_and_hourly_budget(monkeypatch, tmp_path, caplog):
    now = [1000.0]
    monkeypatch.setattr(us_reddit.time, "monotonic", lambda: now[0])
    monkeypatch.setenv("CONTEXT_SERVICE_REDDIT_ACCESS_MODE", "official")
    monkeypatch.setenv("CONTEXT_SERVICE_REDDIT_MAX_REQUESTS_PER_HOUR", "4")
    monkeypatch.delenv("CONTEXT_SERVICE_REDDIT_MIN_INTERVAL_SECONDS")
    calls = []
    credentials = ("private-client-identifier", "private-client-secret")
    token = "private-access-token"

    def send(session, method, url, **kwargs):
        assert session.trust_env is False
        calls.append((method, url, kwargs))
        if method == "POST":
            assert kwargs["auth"] == credentials
            assert kwargs["data"] == {"grant_type": "client_credentials"}
            return _response(payload={"access_token": token, "expires_in": 3600})
        assert kwargs["headers"]["Authorization"] == f"Bearer {token}"
        if "q=FAIL&" in url:
            raise requests.RequestException(f"unsafe diagnostic {credentials[1]} {token}")
        return _response(payload=_listing())

    monkeypatch.setattr(requests.Session, "request", send)
    assert "credentials not configured" in us_reddit.fetch_reddit_posts("NVDA")
    assert "invalid Reddit access mode" in us_reddit.fetch_reddit_posts("NVDA", access_mode="other")
    assert calls == []
    monkeypatch.setenv("REDDIT_CLIENT_ID", credentials[0])
    monkeypatch.setenv("REDDIT_CLIENT_SECRET", credentials[1])
    monkeypatch.setenv("REDDIT_USER_AGENT", "test-service/1")

    result = us_reddit.fetch_reddit_posts("NVDA", timeout=6.0)
    assert "sample post" in result
    assert [call[0] for call in calls] == ["POST", "GET"]
    assert calls[0][1] == "https://www.reddit.com/api/v1/access_token"
    assert calls[1][1].startswith("https://oauth.reddit.com/r/")
    assert all(call[2]["timeout"] == 6.0 for call in calls)
    assert all(call[2]["headers"]["User-Agent"] == "test-service/1" for call in calls)
    assert all(call[2]["allow_redirects"] is False for call in calls)
    assert "minimum Reddit request interval" in us_reddit.fetch_reddit_posts("AAPL", timeout=6.0)
    now[0] += 15
    assert "sample post" in us_reddit.fetch_reddit_posts("AAPL", timeout=6.0)
    now[0] += 15
    failed = us_reddit.fetch_reddit_posts("FAIL", timeout=6.0)
    assert "official Reddit API request failed" in failed
    now[0] += 15
    assert "hourly Reddit rate budget exhausted" in us_reddit.fetch_reddit_posts("MSFT")
    assert [call[0] for call in calls] == ["POST", "GET", "GET", "GET"]

    now[0] = 4600.0
    assert "sample post" in us_reddit.fetch_reddit_posts("MSFT", timeout=6.0)
    assert [call[0] for call in calls] == ["POST", "GET", "GET", "GET", "POST", "GET"]
    stored = (tmp_path / "social-history/reddit/NVDA.jsonl").read_text()
    for secret in (*credentials, token):
        assert secret not in stored + result + failed + caplog.text


@pytest.mark.parametrize("invalid", ["", " ", "abc", "NaN", "inf", "-1"])
def test_bad_rate_settings_keep_safe_defaults_or_clamp_negative_values(monkeypatch, invalid):
    monkeypatch.setenv("CONTEXT_SERVICE_REDDIT_MAX_REQUESTS_PER_HOUR", invalid)
    monkeypatch.setenv("CONTEXT_SERVICE_REDDIT_MIN_INTERVAL_SECONDS", invalid)
    monkeypatch.setattr(us_reddit.time, "monotonic", lambda: 1000.0)
    monkeypatch.setattr(curl_requests, "get", lambda *args, **kwargs: _response(payload=_listing()))

    def fetch(symbol):
        return us_reddit.fetch_reddit_posts(symbol, timeout=1, inter_request_delay=0)

    if invalid == "-1":
        assert "hourly Reddit rate budget exhausted" in fetch("NVDA")
        monkeypatch.setenv("CONTEXT_SERVICE_REDDIT_MAX_REQUESTS_PER_HOUR", "2")
        assert "sample post" in fetch("NVDA")
        assert "sample post" in fetch("AMD")
    else:
        assert "sample post" in fetch("NVDA")
        assert "minimum Reddit request interval" in fetch("AMD")


def test_official_search_401_discards_token_and_renews_it_on_next_call(monkeypatch):
    monkeypatch.setenv("REDDIT_CLIENT_ID", "test-client")
    monkeypatch.setenv("REDDIT_CLIENT_SECRET", "test-secret")
    calls = []
    tokens = iter(("rejected-token", "renewed-token"))

    def send(session, method, url, **kwargs):
        calls.append(method)
        if method == "POST":
            return _response(payload={"access_token": next(tokens), "expires_in": 3600})
        if kwargs["headers"]["Authorization"] == "Bearer rejected-token":
            return _response(status=401)
        assert kwargs["headers"]["Authorization"] == "Bearer renewed-token"
        return _response(payload=_listing())

    monkeypatch.setattr(requests.Session, "request", send)
    options = dict(access_mode="official", inter_request_delay=0)
    assert "HTTP 401" in us_reddit.fetch_reddit_posts("NVDA", **options)
    assert calls == ["POST", "GET"]
    assert "sample post" in us_reddit.fetch_reddit_posts("NVDA", **options)
    assert calls == ["POST", "GET", "POST", "GET"]
