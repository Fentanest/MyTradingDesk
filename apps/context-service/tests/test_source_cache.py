from __future__ import annotations

from concurrent.futures import ThreadPoolExecutor
import threading

from service.providers.adapters import source_cache as source_cache_module
from service.providers.adapters.source_cache import SingleFlightTTLCache


def test_single_flight_collapses_concurrent_loads_and_force_refresh_replaces_value():
    cache = SingleFlightTTLCache()
    gate = threading.Barrier(8)
    calls = 0
    lock = threading.Lock()

    def loader():
        nonlocal calls
        with lock:
            calls += 1
            value = calls
        return value

    def request():
        gate.wait()
        return cache.get_or_load("fed", loader, ttl_seconds=900)

    with ThreadPoolExecutor(max_workers=8) as executor:
        values = list(executor.map(lambda _index: request(), range(8)))

    assert calls == 1
    assert values == [1] * 8
    assert cache.get_or_load("fed", loader, ttl_seconds=900, force_refresh=True) == 2
    assert cache.get_or_load("fed", loader, ttl_seconds=900) == 2


def test_waiter_retries_as_new_leader_after_first_leader_failure(monkeypatch):
    cache = SingleFlightTTLCache()
    clock = [0.0]
    monkeypatch.setattr(source_cache_module.time, "monotonic", lambda: clock[0])
    assert cache.get_or_load("fed", lambda: "expired", ttl_seconds=1) == "expired"
    clock[0] = 2.0

    leader_started = threading.Event()
    release_failure = threading.Event()
    calls = 0
    lock = threading.Lock()

    def loader():
        nonlocal calls
        with lock:
            calls += 1
            call = calls
        if call == 1:
            leader_started.set()
            release_failure.wait(timeout=2)
            raise RuntimeError("temporary upstream failure")
        return "fresh"

    with ThreadPoolExecutor(max_workers=2) as executor:
        leader = executor.submit(cache.get_or_load, "fed", loader, ttl_seconds=900)
        assert leader_started.wait(timeout=2)
        waiter = executor.submit(cache.get_or_load, "fed", loader, ttl_seconds=900)
        release_failure.set()
        try:
            leader.result(timeout=2)
        except RuntimeError as exc:
            assert str(exc) == "temporary upstream failure"
        else:
            raise AssertionError("first leader must fail")
        assert waiter.result(timeout=2) == "fresh"

    assert calls == 2
