"""Finnhub C2~C8 raw 캐시 계약."""

from __future__ import annotations

from concurrent.futures import ThreadPoolExecutor
from datetime import UTC, datetime, timedelta
import json
import threading
import time

from service.providers.adapters import finnhub_cache, source_cache as source_cache_module, us_finnhub
from service.providers.adapters.source_cache import source_response_cache


class _Response:
    status_code = 200

    def __init__(self, payload):
        self._payload = payload

    def raise_for_status(self):
        return None

    def json(self):
        return self._payload


def setup_function() -> None:
    source_response_cache.clear()


def teardown_function() -> None:
    source_response_cache.clear()


def _use_cache_root(monkeypatch, tmp_path) -> None:
    monkeypatch.setattr(
        finnhub_cache,
        "get_settings",
        lambda: type("Settings", (), {"data_root": str(tmp_path)})(),
    )
    monkeypatch.setenv("FINNHUB_API_KEY", "secret-test-token")


def test_fast_metric_is_singleflight_across_overview_and_short_interest(monkeypatch, tmp_path):
    _use_cache_root(monkeypatch, tmp_path)
    calls: list[str] = []

    def fake_get(url, *, params, timeout):
        del timeout
        path = url.removeprefix(us_finnhub._BASE_URL)
        calls.append(path)
        if path == "/stock/profile2":
            return _Response({"name": "Apple"})
        return _Response({"metric": {"peTTM": 20, "shortInterest": 10}})

    monkeypatch.setattr(us_finnhub.requests, "get", fake_get)

    us_finnhub.get_finnhub_company_overview("AAPL")
    assert us_finnhub.get_finnhub_metric("AAPL")["shortInterest"] == 10

    assert calls.count("/stock/metric") == 1
    assert calls.count("/stock/profile2") == 1


def test_slow_file_cache_survives_process_cache_clear(monkeypatch, tmp_path):
    _use_cache_root(monkeypatch, tmp_path)
    calls = 0

    def fake_get(*args, **kwargs):
        nonlocal calls
        calls += 1
        return _Response([{"period": "2026-08-01"}])

    monkeypatch.setattr(us_finnhub.requests, "get", fake_get)
    first = us_finnhub._get("/stock/recommendation", {"symbol": "AAPL"})
    source_response_cache.clear()
    monkeypatch.setattr(
        us_finnhub.requests,
        "get",
        lambda *args, **kwargs: (_ for _ in ()).throw(AssertionError("file cache must hit")),
    )
    second = us_finnhub._get("/stock/recommendation", {"symbol": "AAPL"})

    assert calls == 1
    assert second.payload == first.payload
    assert second.fetched_at == first.fetched_at
    assert not second.stale


def test_slow_cache_ttl_boundary_and_stale_fallback(monkeypatch, tmp_path):
    _use_cache_root(monkeypatch, tmp_path)
    clock = [datetime(2026, 8, 20, 10, tzinfo=UTC)]
    calls = 0

    def fake_get(*args, **kwargs):
        nonlocal calls
        calls += 1
        return _Response([{"generation": calls}])

    monkeypatch.setattr(finnhub_cache, "_utc_now", lambda: clock[0])
    monkeypatch.setattr(us_finnhub.requests, "get", fake_get)
    first = us_finnhub._get("/stock/earnings", {"symbol": "AAPL", "limit": 4})

    source_response_cache.clear()
    clock[0] += timedelta(seconds=finnhub_cache.ONE_DAY_SECONDS - 1)
    within_ttl = us_finnhub._get("/stock/earnings", {"symbol": "AAPL", "limit": 4})
    assert calls == 1
    assert within_ttl.payload == first.payload

    source_response_cache.clear()
    clock[0] += timedelta(seconds=2)
    refreshed = us_finnhub._get("/stock/earnings", {"symbol": "AAPL", "limit": 4})
    assert calls == 2
    assert refreshed.payload == [{"generation": 2}]

    source_response_cache.clear()
    clock[0] += timedelta(days=2)
    monkeypatch.setattr(
        us_finnhub.requests,
        "get",
        lambda *args, **kwargs: (_ for _ in ()).throw(TimeoutError("down")),
    )
    stale = us_finnhub._get("/stock/earnings", {"symbol": "AAPL", "limit": 4})
    assert stale.payload == refreshed.payload
    assert stale.stale


def test_stale_fallback_uses_short_memory_retry_ttl(monkeypatch, tmp_path):
    _use_cache_root(monkeypatch, tmp_path)
    utc_clock = [datetime(2026, 8, 20, 10, tzinfo=UTC)]
    monotonic_clock = [0.0]
    calls = 0

    def fake_get(*args, **kwargs):
        nonlocal calls
        calls += 1
        return _Response([{"generation": calls}])

    monkeypatch.setattr(finnhub_cache, "_utc_now", lambda: utc_clock[0])
    monkeypatch.setattr(source_cache_module.time, "monotonic", lambda: monotonic_clock[0])
    monkeypatch.setattr(us_finnhub.requests, "get", fake_get)
    endpoint = "/stock/earnings"
    params = {"symbol": "AAPL", "limit": 4}
    first = us_finnhub._get(endpoint, params)

    utc_clock[0] += timedelta(seconds=finnhub_cache.ONE_DAY_SECONDS + 1)
    monotonic_clock[0] += finnhub_cache.ONE_DAY_SECONDS + 1
    monkeypatch.setattr(
        us_finnhub.requests,
        "get",
        lambda *args, **kwargs: (_ for _ in ()).throw(TimeoutError("down")),
    )
    stale = us_finnhub._get(endpoint, params)
    assert stale.payload == first.payload
    assert stale.stale

    monkeypatch.setattr(us_finnhub.requests, "get", fake_get)
    assert us_finnhub._get(endpoint, params).stale
    assert calls == 1

    utc_clock[0] += timedelta(seconds=finnhub_cache.FAST_TTL_SECONDS + 1)
    monotonic_clock[0] += finnhub_cache.FAST_TTL_SECONDS + 1
    refreshed = us_finnhub._get(endpoint, params)
    assert not refreshed.stale
    assert refreshed.payload == [{"generation": 2}]
    assert calls == 2


def test_file_cache_age_clamps_memory_ttl_to_remaining_lifetime(monkeypatch, tmp_path):
    _use_cache_root(monkeypatch, tmp_path)
    utc_clock = [datetime(2026, 8, 20, 10, tzinfo=UTC)]
    monotonic_clock = [0.0]
    calls = 0

    def fake_get(*args, **kwargs):
        nonlocal calls
        calls += 1
        return _Response([{"generation": calls}])

    monkeypatch.setattr(finnhub_cache, "_utc_now", lambda: utc_clock[0])
    monkeypatch.setattr(source_cache_module.time, "monotonic", lambda: monotonic_clock[0])
    monkeypatch.setattr(us_finnhub.requests, "get", fake_get)
    endpoint = "/stock/recommendation"
    params = {"symbol": "AAPL"}
    first = us_finnhub._get(endpoint, params)
    source_response_cache.clear()

    utc_clock[0] += timedelta(hours=23)
    monotonic_clock[0] += 23 * 60 * 60
    file_hit = us_finnhub._get(endpoint, params)
    assert file_hit.payload == first.payload
    assert calls == 1

    utc_clock[0] += timedelta(hours=1, seconds=1)
    monotonic_clock[0] += 60 * 60 + 1
    refreshed = us_finnhub._get(endpoint, params)
    assert refreshed.payload == [{"generation": 2}]
    assert calls == 2


def test_original_fetched_at_is_rendered_after_file_hit(monkeypatch, tmp_path):
    _use_cache_root(monkeypatch, tmp_path)
    clock = [datetime(2026, 8, 20, 10, tzinfo=UTC)]

    def fake_get(url, *, params, timeout):
        del params, timeout
        if url.endswith("/stock/recommendation"):
            return _Response([{"period": "2026-08-01"}])
        return _Response([{"period": "2026-06-30"}])

    monkeypatch.setattr(finnhub_cache, "_utc_now", lambda: clock[0])
    monkeypatch.setattr(us_finnhub.requests, "get", fake_get)
    first = us_finnhub.get_finnhub_broker_reports("AAPL")
    source_response_cache.clear()
    clock[0] += timedelta(hours=12)
    second = us_finnhub.get_finnhub_broker_reports("AAPL")

    assert "- 수집 시각: 2026-08-20T10:00:00Z" in first
    assert "- 수집 시각: 2026-08-20T10:00:00Z" in second


def test_global_news_and_fda_share_one_request_identity(monkeypatch, tmp_path):
    _use_cache_root(monkeypatch, tmp_path)
    counts = {"/news": 0, "/fda-advisory-committee-calendar": 0}

    def fake_get(url, *, params, timeout):
        del params, timeout
        path = url.removeprefix(us_finnhub._BASE_URL)
        counts[path] += 1
        return _Response([])

    monkeypatch.setattr(us_finnhub.requests, "get", fake_get)
    for _ticker in range(68):
        us_finnhub.get_finnhub_global_news("2026-08-20")
        us_finnhub._get(
            "/fda-advisory-committee-calendar",
            {"from": "2025-08-20", "to": "2026-08-20"},
        )

    assert counts == {"/news": 1, "/fda-advisory-committee-calendar": 1}


def test_global_news_fast_cache_is_scoped_to_general_category():
    assert finnhub_cache.cache_policy("/news", {"category": "general", "minId": 0}) == (
        finnhub_cache.FAST_TTL_SECONDS,
        False,
    )
    assert finnhub_cache.cache_policy("/news", {"category": "forex", "minId": 0}) is None
    assert finnhub_cache.cache_policy("/news", {}) is None


def test_corrupt_schema_params_and_partial_envelopes_are_cache_misses(monkeypatch, tmp_path):
    _use_cache_root(monkeypatch, tmp_path)
    endpoint = "/stock/insider-sentiment"
    params = {"symbol": "AAPL", "from": "2025-08-20", "to": "2026-08-20"}
    path = finnhub_cache.cache_path(endpoint, params)
    path.parent.mkdir(parents=True)
    bad_envelopes = (
        "not-json",
        json.dumps({"schema_version": 999, "endpoint": endpoint, "normalized_params": params, "fetched_at": "2026-08-20T10:00:00Z", "payload": []}),
        json.dumps({"schema_version": 1, "endpoint": endpoint, "normalized_params": {"symbol": "MSFT"}, "fetched_at": "2026-08-20T10:00:00Z", "payload": []}),
        json.dumps({"schema_version": 1, "endpoint": endpoint, "normalized_params": params, "fetched_at": "2026-08-20T10:00:00Z"}),
    )
    calls = 0

    def fake_get(*args, **kwargs):
        nonlocal calls
        calls += 1
        return _Response([{"ok": calls}])

    monkeypatch.setattr(us_finnhub.requests, "get", fake_get)
    for bad in bad_envelopes:
        path.write_text(bad, encoding="utf-8")
        source_response_cache.clear()
        result = us_finnhub._get(endpoint, params)
        assert result.payload == [{"ok": calls}]
        assert json.loads(path.read_text(encoding="utf-8"))["payload"] == result.payload
        assert not list(path.parent.glob(".*.tmp"))
    assert calls == len(bad_envelopes)


def test_token_is_excluded_from_identity_file_and_envelope(monkeypatch, tmp_path):
    _use_cache_root(monkeypatch, tmp_path)
    endpoint = "/stock/profile2"
    params = {"symbol": "AAPL", "token": "caller-leak-token"}
    observed_params = []

    def fake_get(url, *, params, timeout):
        del url, timeout
        observed_params.append(params)
        return _Response({"name": "Apple"})

    monkeypatch.setattr(us_finnhub.requests, "get", fake_get)
    result = us_finnhub._get(endpoint, params)
    path = finnhub_cache.cache_path(endpoint, params)
    stored = path.read_text(encoding="utf-8")

    assert result.normalized_params == {"symbol": "AAPL"}
    assert observed_params[0]["token"] == "secret-test-token"
    assert "secret-test-token" not in str(path)
    assert "secret-test-token" not in stored
    assert "caller-leak-token" not in stored


def test_force_refresh_uses_same_key_singleflight(monkeypatch, tmp_path):
    _use_cache_root(monkeypatch, tmp_path)
    calls = 0
    lock = threading.Lock()

    def fake_get(*args, **kwargs):
        nonlocal calls
        with lock:
            calls += 1
        time.sleep(0.05)
        return _Response([{"ok": True}])

    monkeypatch.setattr(us_finnhub.requests, "get", fake_get)
    with ThreadPoolExecutor(max_workers=8) as executor:
        results = list(
            executor.map(
                lambda _index: us_finnhub._get(
                    "/stock/recommendation",
                    {"symbol": "AAPL"},
                    force_refresh=True,
                ),
                range(8),
            )
        )

    assert calls == 1
    assert all(result.payload == [{"ok": True}] for result in results)
