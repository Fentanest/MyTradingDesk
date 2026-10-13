"""링키지 블록은 종목 무관이므로 같은 (기준일, 창) 이면 재수집하지 않는다.

번들은 티커 단위로 빌드되는데 이 블록만 market-wide 다. 메모가 없으면 종목마다
FRED 6 + yfinance 2 + ECOS 2 = 10 요청이 반복되고, 유니버스 스캔(@ALL/@KR 수천
종목)에서는 그대로 레이트리밋에 걸린다.
"""

from __future__ import annotations

from service.providers.adapters import kr_macro_linkage as mod

from kr_macro_linkage_test_support import bundle_fetcher, build_series, monthly_points, split_bundles


def _counting_fetchers():
    """실제 페처 자리에 꽂을 카운터 달린 가짜 3종."""
    us_bundle, index_bundle, rates_bundle = split_bundles(
        build_series(), monthly=monthly_points()
    )
    inner = {
        "us": bundle_fetcher(us_bundle),
        "index": bundle_fetcher(index_bundle),
        "rates": bundle_fetcher(rates_bundle),
    }
    calls = {"us": 0, "index": 0, "rates": 0}

    def make(name):
        def _fetch(*args, **kwargs):
            calls[name] += 1
            return inner[name](*args, **kwargs)

        return _fetch

    return calls, make("us"), make("index"), make("rates")


def _patch_module_fetchers(monkeypatch, us, index, rates):
    # 메모는 주입 인자가 없을 때만 동작하므로 모듈 레벨 페처를 갈아끼운다.
    monkeypatch.setattr(mod, "fetch_us_macro_daily", us)
    monkeypatch.setattr(mod, "fetch_kr_index_daily", index)
    monkeypatch.setattr(mod, "fetch_kr_rates_daily", rates)


def test_same_date_is_served_from_memo(monkeypatch):
    mod.clear_macro_linkage_memo()
    calls, us, index, rates = _counting_fetchers()
    _patch_module_fetchers(monkeypatch, us, index, rates)

    first = mod.fetch_us_kr_macro_linkage(analysis_date="2026-05-23")
    second = mod.fetch_us_kr_macro_linkage(analysis_date="2026-05-23")
    third = mod.fetch_us_kr_macro_linkage(analysis_date="2026-05-23")

    assert first == second == third
    assert calls == {"us": 1, "index": 1, "rates": 1}


def test_a_different_date_refetches(monkeypatch):
    mod.clear_macro_linkage_memo()
    calls, us, index, rates = _counting_fetchers()
    _patch_module_fetchers(monkeypatch, us, index, rates)

    mod.fetch_us_kr_macro_linkage(analysis_date="2026-05-23")
    mod.fetch_us_kr_macro_linkage(analysis_date="2026-05-22")

    assert calls == {"us": 2, "index": 2, "rates": 2}


def test_a_different_window_refetches(monkeypatch):
    mod.clear_macro_linkage_memo()
    calls, us, index, rates = _counting_fetchers()
    _patch_module_fetchers(monkeypatch, us, index, rates)

    mod.fetch_us_kr_macro_linkage(analysis_date="2026-05-23", max_table_rows=12)
    mod.fetch_us_kr_macro_linkage(analysis_date="2026-05-23", max_table_rows=20)

    assert calls == {"us": 2, "index": 2, "rates": 2}


def test_expired_entries_are_refetched(monkeypatch):
    mod.clear_macro_linkage_memo()
    calls, us, index, rates = _counting_fetchers()
    _patch_module_fetchers(monkeypatch, us, index, rates)

    mod.fetch_us_kr_macro_linkage(analysis_date="2026-05-23")
    monkeypatch.setattr(
        mod, "monotonic", lambda: __import__("time").monotonic() + mod._MEMO_TTL_SECONDS + 1
    )
    mod.fetch_us_kr_macro_linkage(analysis_date="2026-05-23")

    assert calls == {"us": 2, "index": 2, "rates": 2}


def test_failures_are_not_cached(monkeypatch):
    mod.clear_macro_linkage_memo()
    calls = {"n": 0}

    def dead(*_args, **_kwargs):
        calls["n"] += 1
        raise RuntimeError("vendor down")

    _patch_module_fetchers(monkeypatch, dead, dead, dead)

    first = mod.fetch_us_kr_macro_linkage(analysis_date="2026-05-23")
    second = mod.fetch_us_kr_macro_linkage(analysis_date="2026-05-23")

    assert first.startswith(mod.UNAVAILABLE_PREFIX)
    assert second.startswith(mod.UNAVAILABLE_PREFIX)
    # 실패를 캐시하면 TTL 동안 계속 빈손이 된다 — 반드시 재시도돼야 한다.
    assert calls["n"] > 3


def test_injected_fetchers_bypass_the_memo(monkeypatch):
    """테스트/대체 구현 주입 시에는 메모를 타면 안 된다(결정성 유지)."""
    mod.clear_macro_linkage_memo()
    calls, us, index, rates = _counting_fetchers()

    for _ in range(3):
        mod.fetch_us_kr_macro_linkage(
            analysis_date="2026-05-23",
            fetch_us_macro_fn=us,
            fetch_kr_index_fn=index,
            fetch_kr_rates_fn=rates,
        )

    assert calls == {"us": 3, "index": 3, "rates": 3}
