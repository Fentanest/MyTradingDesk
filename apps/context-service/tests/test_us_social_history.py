from __future__ import annotations

import json
from datetime import UTC, datetime

import pytest
from us_reddit_test_support import bytes_response, patch_urlopen

from service.providers.adapters import _clock, us_reddit, us_social_store, us_stocktwits
from service.providers.panel_meta_content import extract_community_entries
from service.scope_profiles import get_us_context_scope_profile


def _reddit_listing(posts):
    return {
        "data": {
            "children": [
                {"data": {"id": key, "subreddit": "stocks", "title": key, "created_utc": stamp}}
                for key, stamp in posts
            ],
        },
    }


@pytest.mark.parametrize("source", ["reddit", "stocktwits"])
def test_both_sources_store_all_observations_and_render_only_the_utc_window(monkeypatch, tmp_path, source):
    today = [datetime(2026, 6, 18, 23, 30, tzinfo=_clock.ET)]
    monkeypatch.setattr(_clock, "et_now", lambda: today[0])
    # At this ET wall time it is already June 19 UTC. June 11 still gets a live fetch.
    posts = [
        ("next-day-post", "2026-06-12T00:00:00Z"),
        ("middle-post", "2026-06-11T23:59:59.999999Z"),
        ("first-post", "2026-06-08T20:00:00-04:00"),
        ("too-old-post", "2026-06-08T23:59:59.999999Z"),
        ("no-time-post", None),
        ("bad-time-post", "2026-06-11T12:00:00"),
    ]
    calls = []

    if source == "reddit":
        def fetch(url, timeout):
            calls.append(url)
            return _reddit_listing([
                (name, us_social_store.parse_published_timestamp(stamp))
                for name, stamp in posts
            ])

        monkeypatch.setattr(us_reddit, "_fetch_browser_json_via_curl_cffi", fetch)

        def render(day, limit=3, days=2):
            return us_reddit.fetch_reddit_posts(
                "NVDA", subreddits=("stocks",), limit_per_sub=limit,
                analysis_date=day, look_back_days=days,
            )
    else:
        def fetch(ticker, timeout):
            calls.append(ticker)
            return {"messages": [
                {"id": name, "created_at": stamp, "body": name, "user": {"username": "tester"}}
                for name, stamp in posts
            ]}

        monkeypatch.setattr(us_stocktwits, "fetch_stocktwits_payload", fetch)

        def render(day, limit=3, days=2):
            return us_stocktwits.fetch_stocktwits_messages(
                "NVDA", limit=limit, analysis_date=day, look_back_days=days,
            )

    first_result = render("2026-06-11", limit=1)
    assert "middle-post" in first_result
    assert "first-post" not in first_result
    assert len(calls) == 1
    path = tmp_path / "social-history" / source / "NVDA.jsonl"
    before = path.read_bytes()
    saved = [json.loads(line) for line in before.splitlines()]
    assert {row["record_id"] for row in saved} == {name for name, _ in posts[:4]}
    assert all(row["published_at"].endswith("Z") and row["collected_at"].endswith("Z") for row in saved)

    today[0] = datetime(2026, 6, 20, 12, tzinfo=_clock.ET)
    us_reddit._reset_request_state()
    past_result = render("2026-06-11")
    assert past_result.index("middle-post") < past_result.index("first-post")
    for excluded in ("next-day-post", "too-old-post", "no-time-post", "bad-time-post"):
        assert excluded not in past_result
    assert "2026-06-09T00:00:00Z" in past_result
    assert "next-day-post" in render("2026-06-12", days=0)
    assert "unavailable" in render("2026-06-01")
    assert "no observations stored" in render("2026-06-01")
    assert len(calls) == 1
    assert path.read_bytes() == before
    if source == "stocktwits":
        entries = extract_community_entries(past_result, [])
        assert [entry["excerpt"] for entry in entries] == ["middle-post", "first-post"]


@pytest.mark.parametrize("source", ["reddit", "stocktwits"])
def test_today_reports_live_failure_and_shows_timed_local_history(monkeypatch, source):
    monkeypatch.setattr(_clock, "et_now", lambda: datetime(2026, 6, 11, 12, tzinfo=_clock.ET))
    stamp = "2026-06-11T12:00:00Z"
    us_social_store.append_records(source, "NVDA", [{
        "record_id": "kept",
        "created_utc": us_social_store.parse_published_timestamp(stamp),
        "subreddit": "stocks", "title": "kept", "body": "kept", "user": "tester", "sentiment": None,
    }])

    if source == "reddit":
        def blocked(*args):
            raise us_reddit._RedditFetchError("HTTP 403", blocked=True)

        monkeypatch.setattr(us_reddit, "_fetch_browser_json_via_curl_cffi", blocked)
        result = us_reddit.fetch_reddit_posts("NVDA", subreddits=("stocks",), analysis_date="2026-06-11")
    else:
        def blocked(*args, **kwargs):
            raise us_stocktwits.StocktwitsHTTPError(503)

        monkeypatch.setattr(us_stocktwits, "fetch_stocktwits_payload", blocked)
        result = us_stocktwits.fetch_stocktwits_messages("NVDA", analysis_date="2026-06-11")

    assert "live collection failed (HTTP " in result.splitlines()[0]
    assert "locally stored" in result.splitlines()[0]
    assert stamp in result
    assert "kept" in result


def test_reddit_store_is_append_only_and_enriches_without_changing_the_date(tmp_path):
    original = {"record_id": "post", "created_utc": 1_000.25, "title": "old observed title",
                "collection_mode": "rss", "score": None, "num_comments": None}
    us_social_store.append_records("reddit", "A/B", [original])
    path = tmp_path / "social-history" / "reddit" / "A%2FB.jsonl"
    good = path.read_bytes()
    us_social_store.append_records("reddit", "A/B", [original])
    assert path.read_bytes() == good

    with path.open("ab") as file:
        file.write(b'{"broken": "\xff')
    damaged = path.read_bytes()
    enriched = {**original, "created_utc": 2_000.0, "score": 0, "num_comments": 2,
                "collection_mode": "official", "title": "new title"}
    us_social_store.append_records("reddit", "A/B", [enriched])
    assert path.read_bytes().startswith(damaged)
    [post] = us_social_store.read_window("reddit", "A/B", 1_000, 1_001)
    assert post["title"] == "old observed title"
    assert post["created_utc"] == 1_000.25
    assert post["published_at"] == "1970-01-01T00:16:40.250000Z"
    assert (post["score"], post["num_comments"], post["collection_mode"]) == (0, 2, "official")
    assert us_social_store.read_window("reddit", "A/B", 1_001, 3_000) == []


def test_lookback_overrides_from_specific_to_shared_to_default(monkeypatch):
    day = datetime(2026, 6, 11, tzinfo=_clock.ET).date()

    def start(source, override=None):
        return us_social_store.publication_window(source, day, override)[0].isoformat()

    assert start("reddit") == "2026-06-04"
    monkeypatch.setenv("CONTEXT_SERVICE_SOCIAL_LOOKBACK_DAYS", "3")
    monkeypatch.setenv("CONTEXT_SERVICE_REDDIT_LOOKBACK_DAYS", "1")
    assert start("stocktwits") == "2026-06-08"
    assert start("reddit") == "2026-06-10"
    assert start("reddit", -1) == "2026-06-11"


@pytest.mark.parametrize(
    ("day", "days", "listing", "confirmed_empty"),
    [
        ("2026-06-11", 6, {"children": []}, True),
        ("2026-06-11", 7, {"children": []}, False),
        ("2026-06-10", 1, {"children": []}, False),
        ("2026-06-11", 1, {"children": [], "after": "next"}, False),
        ("2026-06-11", 1, {"children": [{}, {}, {}]}, False),
    ],
)
def test_reddit_empty_requires_current_window_and_exhausted_week(monkeypatch, day, days, listing, confirmed_empty):
    monkeypatch.setattr(_clock, "et_now", lambda: datetime(2026, 6, 11, 12, tzinfo=_clock.ET))
    monkeypatch.setattr(us_reddit, "_fetch_browser_json_via_curl_cffi", lambda *args: {"data": listing})
    result = us_reddit.fetch_reddit_posts(
        "NVDA", subreddits=("stocks",), limit_per_sub=1, analysis_date=day, look_back_days=days,
    )
    expected = "<no Reddit posts found mentioning NVDA across r/stocks in " if confirmed_empty else "<Reddit unavailable"
    assert result.startswith(expected)


def test_rss_empty_page_and_next_link_have_different_coverage(monkeypatch):
    monkeypatch.setattr(_clock, "et_now", lambda: datetime(2026, 6, 11, 12, tzinfo=_clock.ET))
    feed = b'<feed xmlns="http://www.w3.org/2005/Atom">'
    patch_urlopen(
        monkeypatch,
        bytes_response(feed + b"</feed>"),
        bytes_response(feed + b'<link rel="next" href="https://example.test/next" /></feed>'),
    )
    options = dict(access_mode="rss", analysis_date="2026-06-11", look_back_days=1, inter_request_delay=0)
    assert us_reddit.fetch_reddit_posts("NVDA", **options).startswith("<no Reddit posts found")
    assert us_reddit.fetch_reddit_posts("AAPL", **options).startswith("<Reddit unavailable")


@pytest.mark.parametrize(
    ("day", "stamps", "confirmed_empty"),
    [
        ("2026-06-11", [], True),
        ("2026-06-11", ["2026-06-09T23:59:59Z"], True),
        ("2026-06-11", ["2026-06-12T00:00:00Z"], False),
        ("2026-06-11", [None], False),
        ("2026-06-10", [], False),
    ],
)
def test_stocktwits_empty_requires_current_window_and_feed_coverage(monkeypatch, day, stamps, confirmed_empty):
    monkeypatch.setattr(_clock, "et_now", lambda: datetime(2026, 6, 11, 12, tzinfo=_clock.ET))
    monkeypatch.setattr(us_stocktwits, "fetch_stocktwits_payload", lambda *args, **kwargs: {
        "messages": [{"id": idx, "created_at": stamp, "body": "outside"} for idx, stamp in enumerate(stamps)],
    })
    result = us_stocktwits.fetch_stocktwits_messages("NVDA", analysis_date=day, look_back_days=1)
    expected = "<no StockTwits messages found for $NVDA in " if confirmed_empty else "<StockTwits unavailable"
    assert result.startswith(expected)
    assert "outside" not in result


def test_empty_live_window_uses_observed_utc_day_after_et_evening_rollover(monkeypatch):
    monkeypatch.setattr(_clock, "et_now", lambda: datetime(2026, 6, 11, 23, 30, tzinfo=_clock.ET))
    monkeypatch.setattr(us_reddit, "_fetch_browser_json_via_curl_cffi", lambda *args: {"data": {"children": []}})
    monkeypatch.setattr(us_stocktwits, "fetch_stocktwits_payload", lambda *args, **kwargs: {"messages": []})

    for fetch in (us_reddit.fetch_reddit_posts, us_stocktwits.fetch_stocktwits_messages):
        assert fetch("NVDA", analysis_date="2026-06-12", look_back_days=1).startswith("<no ")
        assert "unavailable" in fetch("NVDA", analysis_date="2026-06-13", look_back_days=1)


def test_invalid_lookback_env_uses_next_default_and_published_time_allows_spaces(monkeypatch):
    day = datetime(2026, 6, 11, tzinfo=UTC).date()
    monkeypatch.setenv("CONTEXT_SERVICE_SOCIAL_LOOKBACK_DAYS", "3")
    for invalid in ("", " ", "abc", "NaN", "inf"):
        monkeypatch.setenv("CONTEXT_SERVICE_REDDIT_LOOKBACK_DAYS", invalid)
        monkeypatch.setenv("CONTEXT_SERVICE_US_PANEL_REDDIT_LOOK_BACK_DAYS", invalid)
        assert us_social_store.publication_window("reddit", day, None)[0].isoformat() == "2026-06-08"
        assert get_us_context_scope_profile("community").reddit_look_back_days == 7
    monkeypatch.setenv("CONTEXT_SERVICE_SOCIAL_LOOKBACK_DAYS", "NaN")
    monkeypatch.setenv("CONTEXT_SERVICE_US_PANEL_REDDIT_LOOK_BACK_DAYS", "-1")
    assert us_social_store.publication_window("reddit", day, None)[0].isoformat() == "2026-06-04"
    assert get_us_context_scope_profile("community").reddit_look_back_days == 0
    assert us_social_store.parse_published_timestamp("  2026-06-11T00:00:00Z\n") == datetime(2026, 6, 11, tzinfo=UTC).timestamp()
