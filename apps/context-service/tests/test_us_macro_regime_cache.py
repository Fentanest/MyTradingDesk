"""미장 FRED 국면의 요청 정체성·룩어헤드·실패 캐시 계약."""

from __future__ import annotations

from service.providers.adapters import us_macro_regime
from service.providers.adapters.source_cache import source_response_cache
from service.providers.adapters.us_macro_fred import FredSeries


def setup_function() -> None:
    source_response_cache.clear()


def teardown_function() -> None:
    source_response_cache.clear()


def _series_map(aliases: list[str], marker: float = 1.0) -> dict[str, FredSeries]:
    return {
        alias: FredSeries(
            alias=alias,
            series_id=us_macro_regime.resolve_series_id(alias),
            points=(("2026-08-20", marker),),
        )
        for alias in aliases
    }


def test_fred_regime_map_is_shared_across_68_tickers(monkeypatch):
    calls: list[tuple[tuple[str, ...], str, str]] = []

    def fake_fetch(aliases, *, observation_start, observation_end, timeout_seconds):
        del timeout_seconds
        calls.append((tuple(aliases), observation_start, observation_end))
        return _series_map(list(aliases))

    monkeypatch.setattr(us_macro_regime, "fetch_fred_series_map", fake_fetch)

    rendered = [us_macro_regime.fetch_us_macro_regime("2026-08-20") for _ticker in range(68)]

    assert len(calls) == 1
    assert len(calls[0][0]) == 9
    assert calls[0][2] == "2026-08-20"
    assert len({line.split("- 수집 시각: ", 1)[1].splitlines()[0] for line in rendered}) == 1


def test_fred_regime_cache_key_separates_analysis_dates(monkeypatch):
    calls: list[str] = []

    def fake_fetch(aliases, *, observation_start, observation_end, timeout_seconds):
        del observation_start, timeout_seconds
        calls.append(observation_end)
        marker = 20.0 if observation_end == "2026-08-20" else 19.0
        return _series_map(list(aliases), marker)

    monkeypatch.setattr(us_macro_regime, "fetch_fred_series_map", fake_fetch)

    current = us_macro_regime.fetch_us_macro_regime("2026-08-20")
    historical = us_macro_regime.fetch_us_macro_regime("2026-08-19")

    assert calls == ["2026-08-20", "2026-08-19"]
    assert "20.000" in current
    assert "19.000" in historical


def test_fred_regime_all_failure_is_not_cached(monkeypatch):
    calls = 0

    def fake_fetch(aliases, *, observation_start, observation_end, timeout_seconds):
        nonlocal calls
        del observation_start, observation_end, timeout_seconds
        calls += 1
        return {
            alias: FredSeries(
                alias=alias,
                series_id=us_macro_regime.resolve_series_id(alias),
                error="TimeoutError",
            )
            for alias in aliases
        }

    monkeypatch.setattr(us_macro_regime, "fetch_fred_series_map", fake_fetch)

    first = us_macro_regime.fetch_us_macro_regime("2026-08-20")
    second = us_macro_regime.fetch_us_macro_regime("2026-08-20")

    assert calls == 2
    assert first == second == "<US macro regime unavailable for 2026-08-20: FRED returned no usable series>"


def test_fred_regime_empty_map_is_not_cached(monkeypatch):
    calls = 0

    def fake_fetch(aliases, *, observation_start, observation_end, timeout_seconds):
        nonlocal calls
        del aliases, observation_start, observation_end, timeout_seconds
        calls += 1
        return {}

    monkeypatch.setattr(us_macro_regime, "fetch_fred_series_map", fake_fetch)

    first = us_macro_regime.fetch_us_macro_regime("2026-08-20")
    second = us_macro_regime.fetch_us_macro_regime("2026-08-20")

    assert calls == 2
    assert first == second == "<US macro regime unavailable for 2026-08-20: FRED returned no usable series>"


def test_invalid_alias_is_contained_before_cache_key(monkeypatch):
    alias = "bank of japan policy rate"
    monkeypatch.setattr(
        us_macro_regime,
        "fetch_fred_series_map",
        lambda aliases, **_kwargs: {
            aliases[0]: FredSeries(alias=aliases[0], series_id=aliases[0], error="ValueError")
        },
    )

    snapshot = us_macro_regime._fetch_regime_series_snapshot(
        [alias],
        observation_start="2026-01-01",
        observation_end="2026-08-20",
        timeout_seconds=1.0,
        force_refresh=True,
    )

    assert snapshot.series_map[alias].error == "ValueError"


def test_fred_regime_partial_result_and_original_fetch_time_are_cached(monkeypatch):
    calls = 0
    times = iter(("2026-08-20T10:00:00Z", "2026-08-20T10:01:00Z"))

    def fake_fetch(aliases, *, observation_start, observation_end, timeout_seconds):
        nonlocal calls
        del observation_start, observation_end, timeout_seconds
        calls += 1
        result = _series_map(list(aliases))
        failed = aliases[-1]
        result[failed] = FredSeries(
            alias=failed,
            series_id=us_macro_regime.resolve_series_id(failed),
            error="TimeoutError",
        )
        return result

    monkeypatch.setattr(us_macro_regime, "fetch_fred_series_map", fake_fetch)
    monkeypatch.setattr(us_macro_regime, "_fetched_at", lambda: next(times))

    first = us_macro_regime.fetch_us_macro_regime("2026-08-20")
    second = us_macro_regime.fetch_us_macro_regime("2026-08-20")

    assert calls == 1
    assert "2026-08-20T10:00:00Z" in first
    assert "2026-08-20T10:00:00Z" in second
    assert "unavailable (TimeoutError)" in first
