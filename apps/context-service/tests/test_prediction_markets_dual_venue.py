"""Prediction-market dual-venue 상태·451 회로·후보 병합 계약."""

from __future__ import annotations

import json
import logging
import threading
from concurrent.futures import ThreadPoolExecutor
from datetime import UTC, datetime
from decimal import Decimal

import pytest

from service.providers.adapters import prediction_markets as pm
from service.providers.adapters.source_cache import source_response_cache

NOW = datetime(2026, 8, 20, 16, tzinfo=UTC)


def _venue(
    name: str,
    status: str,
    *,
    source: str | None = None,
    degraded: bool = False,
    retryable: bool = False,
    fetched_at: str | None = None,
    scenarios: list[dict] | None = None,
    error: dict | None = None,
) -> dict:
    parsed = None if scenarios is None else {"scenarios": scenarios}
    return {
        "venue": name,
        "status": status,
        "price_source": source,
        "degraded_price": degraded,
        "retryable": retryable,
        "block": f"- {name} value" if scenarios else f"- 상태: {status}",
        "fetched_at": fetched_at,
        "raw": {"venue": name},
        "parsed_result": parsed,
        "error": error,
    }


@pytest.fixture(autouse=True)
def _clear():
    source_response_cache.clear()
    pm._reset_polymarket_circuit_for_tests()
    yield
    source_response_cache.clear()
    pm._reset_polymarket_circuit_for_tests()


def test_kalshi_ok_keeps_topic_ok_when_polymarket_is_legal_451(monkeypatch):
    kalshi = _venue(
        "kalshi",
        "ok",
        source="orderbook_mid",
        fetched_at="2026-08-20T16:00:05Z",
        scenarios=[{"label": "hold", "price_source": "orderbook_mid"}],
    )
    polymarket = _venue(
        "polymarket",
        "unavailable",
        error={"kind": "PolymarketLegalRestrictionError", "legal_restriction": True},
    )
    monkeypatch.setattr(pm.kalshi, "fetch_kalshi_topic", lambda *args, **kwargs: dict(kalshi))
    monkeypatch.setattr(pm, "_polymarket_topic_result", lambda *args, **kwargs: dict(polymarket))

    result = pm.fetch_fed_prediction_markets("us", "2026-08-20", now=NOW)
    topic = result.metadata["topics"]["next_fomc"]

    assert result.status == "ok"
    assert topic["status"] == "ok"
    assert topic["selected_venue"] == "kalshi"
    assert topic["price_source"] == "orderbook_mid"
    assert set(topic["venues"]) == {"kalshi", "polymarket"}
    assert "ComparisonState" not in str(topic)
    assert "comparisons" not in topic["parsed_result"]


def test_alternate_ok_is_selected_and_both_usable_values_are_rendered(monkeypatch):
    kalshi_fail = _venue("kalshi", "unavailable", retryable=True)
    poly_ok = _venue(
        "polymarket",
        "ok",
        source="clob",
        fetched_at="2026-08-20T16:00:10Z",
        scenarios=[{"label": "hold", "price_source": "clob"}],
    )
    monkeypatch.setattr(pm.kalshi, "fetch_kalshi_topic", lambda *args, **kwargs: dict(kalshi_fail))
    monkeypatch.setattr(pm, "_polymarket_topic_result", lambda *args, **kwargs: dict(poly_ok))

    result = pm.fetch_fed_prediction_markets("us", "2026-08-20", now=NOW)
    topic = result.metadata["topics"]["next_fomc"]
    assert topic["status"] == "ok"
    assert topic["selected_venue"] == "polymarket"
    assert topic["price_source"] == "clob"

    kalshi_ok = _venue(
        "kalshi",
        "ok",
        source="orderbook_mid",
        fetched_at="2026-08-20T16:00:05Z",
        scenarios=[{"label": "hold", "price_source": "orderbook_mid"}],
    )
    monkeypatch.setattr(pm.kalshi, "fetch_kalshi_topic", lambda *args, **kwargs: dict(kalshi_ok))
    both = pm.fetch_fed_prediction_markets("us", "2026-08-20", now=NOW, force_refresh=True)
    both_topic = both.metadata["topics"]["next_fomc"]
    assert both_topic["selected_venue"] == "kalshi"
    assert both_topic["fetched_at"] == "2026-08-20T16:00:05Z"
    assert "#### Kalshi" in both_topic["block"]
    assert "#### Polymarket" in both_topic["block"]
    assert "- fetched_at (표시값 중 최초): 2026-08-20T16:00:05Z" in both_topic["block"]
    assert "- fetched_at: 2026-08-20T16:00:10Z" in both_topic["block"]


def test_incomplete_selection_empty_and_null_metadata_contract():
    incomplete = _venue(
        "kalshi",
        "incomplete",
        source="mixed",
        degraded=True,
        retryable=True,
        fetched_at="2026-08-20T16:00:05Z",
        scenarios=[{"label": "hold", "price_source": "orderbook_mid"}],
    )
    unavailable = _venue("polymarket", "unavailable", retryable=True)
    topic = pm._combine_topic_venues("next_fomc", {"kalshi": incomplete, "polymarket": unavailable})
    assert topic["status"] == "incomplete"
    assert topic["selected_venue"] == "kalshi"
    assert topic["price_source"] == "mixed"
    assert topic["degraded_price"]

    empty = _venue("kalshi", "empty")
    both_empty = pm._combine_topic_venues("next_fomc", {"kalshi": empty, "polymarket": _venue("polymarket", "empty")})
    assert both_empty["status"] == "empty"
    assert both_empty["selected_venue"] is None
    assert both_empty["price_source"] is None
    assert not both_empty["degraded_price"]


def test_legal_451_is_one_network_call_for_68_requests_and_one_recovery_probe(monkeypatch):
    calls = 0
    clock = [100.0]

    class Response:
        status_code = 451
        text = "legal restriction"

    def blocked(*args, **kwargs):
        nonlocal calls
        calls += 1
        return Response()

    kalshi_ok = _venue(
        "kalshi",
        "ok",
        source="orderbook_mid",
        fetched_at="2026-08-20T16:00:05Z",
        scenarios=[{"label": "hold", "price_source": "orderbook_mid"}],
    )
    monkeypatch.setattr(pm.time, "monotonic", lambda: clock[0])
    monkeypatch.setattr(pm.requests, "get", blocked)
    monkeypatch.setattr(pm.kalshi, "fetch_kalshi_topic", lambda *args, **kwargs: dict(kalshi_ok))

    results = [pm.fetch_fed_prediction_markets("us", "2026-08-20", now=NOW) for _ticker in range(68)]
    assert calls == 1
    assert all(result.status == "ok" for result in results)
    poly = results[0].metadata["topics"]["next_fomc"]["venues"]["polymarket"]
    assert not poly["retryable"]
    assert poly["error"]["legal_restriction"]

    clock[0] += pm._POLYMARKET_451_TTL_SECONDS - 1
    pm.fetch_fed_prediction_markets("us", "2026-08-20", now=NOW)
    assert calls == 1

    clock[0] += 2
    pm.fetch_fed_prediction_markets("us", "2026-08-20", now=NOW)
    assert calls == 2


def test_451_circuit_logs_open_recovery_probe_and_reblocked_transition(
    monkeypatch,
    caplog,
):
    clock = [100.0]

    class Response:
        status_code = 451
        text = "legal restriction"

    monkeypatch.setattr(pm.time, "monotonic", lambda: clock[0])
    monkeypatch.setattr(pm.requests, "get", lambda *args, **kwargs: Response())
    caplog.set_level(logging.INFO, logger=pm.__name__)

    with pytest.raises(pm.PolymarketLegalRestrictionError):
        pm._polymarket_request("GET", pm.CLOB_MIDPOINTS_URL)
    assert "Polymarket HTTP 451 detected; circuit opened" in caplog.text

    clock[0] += pm._POLYMARKET_451_TTL_SECONDS + 1
    with pytest.raises(pm.PolymarketLegalRestrictionError):
        pm._polymarket_request("GET", pm.CLOB_MIDPOINTS_URL)
    assert "Polymarket 451 recovery probe started" in caplog.text
    assert "Polymarket 451 recovery probe received HTTP 451" in caplog.text


def test_expired_451_circuit_serializes_the_first_recovery_probe(monkeypatch):
    entered = threading.Event()
    release = threading.Event()
    calls = 0

    class Response:
        status_code = 200

        def raise_for_status(self):
            return None

    def recover(*args, **kwargs):
        nonlocal calls
        del args, kwargs
        calls += 1
        if calls == 1:
            entered.set()
            assert release.wait(timeout=2)
        return Response()

    monkeypatch.setattr(pm.requests, "get", recover)
    pm._POLYMARKET_BLOCKED_UNTIL = pm.time.monotonic() - 1

    with ThreadPoolExecutor(max_workers=8) as executor:
        futures = [
            executor.submit(pm._polymarket_request, "GET", pm.CLOB_MIDPOINTS_URL)
            for _index in range(8)
        ]
        assert entered.wait(timeout=2)
        assert calls == 1
        release.set()
        for future in futures:
            assert future.result().status_code == 200

    assert calls == 8


def test_clob_451_circuit_never_blocks_gamma(monkeypatch):
    class Response:
        status_code = 200

        def raise_for_status(self):
            return None

    calls = []
    monkeypatch.setattr(pm.requests, "get", lambda *args, **kwargs: (calls.append(args[0]) or Response()))
    pm._POLYMARKET_BLOCKED_UNTIL = pm.time.monotonic() + 3600

    response = pm._gamma_request(pm.GAMMA_SEARCH_URL)

    assert response.status_code == 200
    assert calls == [pm.GAMMA_SEARCH_URL]


def _comparable_venues(*, polymarket_fetched_at: str = "2026-09-16T18:00:30Z") -> dict:
    return {
        "kalshi": {
            **_venue(
                "kalshi",
                "ok",
                source="orderbook_mid",
                fetched_at="2026-09-16T18:00:00Z",
                scenarios=[
                    {
                        "label": "Hold",
                        "probability": Decimal("0.40"),
                        "price_source": "orderbook_mid",
                        "one_sided": False,
                        "yes_bid_size_fp": Decimal(10),
                        "yes_ask_size_fp": Decimal(12),
                    },
                    {
                        "label": "Cut 25 bps",
                        "probability": Decimal("0.60"),
                        "price_source": "orderbook_mid",
                        "one_sided": False,
                        "yes_bid_size_fp": Decimal(8),
                        "yes_ask_size_fp": Decimal(9),
                    },
                ],
            ),
        },
        "polymarket": {
            **_venue(
                "polymarket",
                "ok",
                source="gamma_only",
                degraded=True,
                fetched_at=polymarket_fetched_at,
                scenarios=[
                    {
                        "label": "Hold",
                        "probability": 0.43,
                        "price_source": "gamma_bbo_mid",
                        "gamma_quality": {
                            "source": "gamma_bbo_mid",
                            "two_sided": True,
                            "liquidity": 1000,
                        },
                    },
                    {
                        "label": "Cut 25 bps",
                        "probability": 0.57,
                        "price_source": "gamma_bbo_mid",
                        "gamma_quality": {
                            "source": "gamma_bbo_mid",
                            "two_sided": True,
                            "liquidity": 900,
                        },
                    },
                ],
            ),
        },
    }


def test_comparison_keeps_numbers_and_gamma_quality_in_one_json_safe_object():
    venues = _comparable_venues()
    for venue in venues.values():
        venue["parsed_result"]["settlement"] = {
            "scheduled_end_at": "2026-09-16T18:00:00Z",
            "rule_texts": ["Federal Reserve FOMC statement target range exactly 25 bps"],
        }

    topic = pm._combine_topic_venues("next_fomc", venues)

    assert topic["comparison"]["status"] == "available"
    assert topic["comparison"]["comparison_quality"] == "gamma_derived"
    assert topic["comparison"]["degraded_price"] is True
    differences = {
        pair["scenario_key"]: pair["difference"]
        for pair in topic["comparison"]["pairs"]
    }
    assert differences == {"cut:25": pytest.approx(0.03), "hold:0": pytest.approx(-0.03)}
    assert "quality=gamma_derived" in topic["block"]
    json.dumps(topic, allow_nan=False)


def test_stale_pair_disables_comparison_and_emits_no_comparison_numbers():
    venues = _comparable_venues(polymarket_fetched_at="2026-09-16T18:02:00Z")
    for venue in venues.values():
        venue["parsed_result"]["settlement"] = {
            "scheduled_end_at": "2026-09-16T18:00:00Z",
            "rule_texts": ["Federal Reserve FOMC statement target range exactly 25 bps"],
        }

    topic = pm._combine_topic_venues("next_fomc", venues)

    assert topic["comparison"] == {
        "status": "disabled",
        "reason": "stale_pair",
        "paired_fetch_delta_seconds": 120.0,
        "settlement": topic["comparison"]["settlement"],
        "pairs": [],
    }
    comparison_block = topic["block"].split("#### Cross-venue comparison", 1)[1]
    assert "비교 숫자 미제공" in comparison_block
    assert "Kalshi=" not in comparison_block


def test_retry_merge_preserves_better_usable_value_and_attempt_history():
    previous = pm._with_initial_attempt(
        _venue(
            "polymarket",
            "ok",
            source="gamma_only",
            degraded=True,
            retryable=True,
            fetched_at="2026-08-20T16:00:00Z",
            scenarios=[{"label": "hold", "price_source": "gamma_only"}],
        )
    )
    worse = _venue(
        "polymarket",
        "unavailable",
        retryable=True,
        fetched_at="2026-08-20T16:30:00Z",
        error={"kind": "TimeoutError"},
    )
    merged = pm._merge_venue_candidate(previous, worse)

    assert merged["status"] == "ok"
    assert merged["price_source"] == "gamma_only"
    assert merged["fetched_at"] == "2026-08-20T16:00:00Z"
    assert len(merged["retry_attempts"]) == 2
    assert merged["retry_attempts"][-1]["error"] == {"kind": "TimeoutError"}
