"""KXFOMCDISSENTCOUNT 관측 전용 수집기의 계산·시각·격리 계약."""

from __future__ import annotations

from datetime import UTC, datetime, timedelta
from decimal import Decimal

import pytest

from service import fomc_dissent_observation as observation
from service import prediction_market_snapshot_scheduler
from service.providers.adapters import prediction_markets


def _market(
    ticker: str,
    *,
    bid: str,
    ask: str,
    bid_size: str = "10",
    ask_size: str = "20",
    open_interest: str = "100",
    volume: str = "5",
) -> dict:
    return {
        "ticker": ticker,
        "yes_sub_title": ticker,
        "status": "active",
        "close_time": "2026-09-16T17:59:00Z",
        "yes_bid_dollars": bid,
        "yes_ask_dollars": ask,
        "yes_bid_size_fp": bid_size,
        "yes_ask_size_fp": ask_size,
        "open_interest_fp": open_interest,
        "volume_24h_fp": volume,
    }


def _result(markets: list[dict], *, fetched_at: str = "2026-08-20T20:30:03Z") -> dict:
    event = {
        "event_ticker": "KXFOMCDISSENTCOUNT-26SEP",
        "title": "How many dissenting votes at the September Fed meeting?",
        "markets": markets,
    }
    return {
        "status": "ok",
        "fetched_at": fetched_at,
        "raw": {
            "selected_event_ticker": event["event_ticker"],
            "pages": [{"events": [event], "cursor": ""}],
            "next_cursor": "",
        },
        "parsed_result": {
            "event_ticker": event["event_ticker"],
            "missing_scenarios": [],
        },
        "error": None,
    }


def test_observation_keeps_raw_quotes_and_decimal_liquidity_metrics():
    result = _result(
        [
            _market(
                "DISSENT-0",
                bid="0.10",
                ask="0.18",
                bid_size="12",
                ask_size="8",
                open_interest="100.5",
                volume="3.25",
            ),
                _market(
                    "DISSENT-1",
                    bid="0.20",
                    ask="0.24",
                    open_interest="100",
                    volume="2",
                ),
        ]
    )

    envelope = observation.build_observation_envelope(
        "2026-08-20",
        result,
        now=datetime(2026, 8, 20, 20, 30, 3, tzinfo=UTC),
    )

    first = envelope["scenario_observations"][0]
    assert first["yes_bid_dollars"] == Decimal("0.10")
    assert first["yes_ask_dollars"] == Decimal("0.18")
    assert first["mid"] == Decimal("0.14")
    assert first["spread_abs"] == Decimal("0.08")
    assert first["spread_rel"] == Decimal("0.08") / Decimal("0.14")
    assert first["min_depth"] == Decimal("8")
    assert first["two_sided"] is True
    assert envelope["aggregate"] == {
        "scenario_count": 2,
        "active_scenario_count": 2,
        "two_sided_scenario_count": 2,
        "open_interest_sum_fp": Decimal("200.5"),
        "open_interest_missing_count": 0,
        "volume_24h_sum_fp": Decimal("5.25"),
        "volume_24h_missing_count": 0,
    }
    assert envelope["raw"] is result["raw"]
    assert envelope["lateness_seconds"] == 3.0
    assert envelope["valid_for_admission"] is True
    assert envelope["invalid_reasons"] == []
    assert envelope["admission"]["all_active_children_pass"] is True


def test_one_failed_active_child_suppresses_whole_event_and_keeps_market_identity():
    envelope = observation.build_observation_envelope(
        "2026-08-20",
        _result(
            [
                _market("PASS", bid="0.10", ask="0.18", bid_size="8", ask_size="8"),
                _market(
                    "FAIL",
                    bid="0.10",
                    ask="0.80",
                    bid_size="2",
                    ask_size="2",
                    open_interest="99",
                    volume="9",
                ),
            ]
        ),
        now=datetime(2026, 8, 20, 20, 30, 3, tzinfo=UTC),
    )

    assert envelope["status"] == "unavailable"
    assert envelope["market_found"] is True
    assert envelope["admission"]["failed_market_tickers"] == ["FAIL"]
    failed = envelope["scenario_observations"][1]
    assert failed["admission_reasons"] == [
        "depth_below_5",
        "spread_too_wide",
        "activity_below_threshold",
    ]


def test_absolute_spread_branch_does_not_require_relative_spread():
    envelope = observation.build_observation_envelope(
        "2026-08-20",
        _result([_market("BOUNDARY", bid="0", ask="0", bid_size="8", ask_size="8")]),
        now=datetime(2026, 8, 20, 20, 30, 3, tzinfo=UTC),
    )

    scenario = envelope["scenario_observations"][0]
    assert scenario["spread_abs"] == Decimal("0")
    assert scenario["spread_rel"] is None
    assert "spread_too_wide" not in scenario["admission_reasons"]
    assert envelope["status"] == "ok"


def test_analyst_result_exposes_bid_ask_interval_not_midpoint(monkeypatch):
    envelope = observation.build_observation_envelope(
        "2026-08-20",
        _result([_market("PASS", bid="0.10", ask="0.18", bid_size="8", ask_size="8")]),
        now=datetime(2026, 8, 20, 20, 30, 3, tzinfo=UTC),
    )
    monkeypatch.setattr(observation, "load_latest_snapshot", lambda *args: envelope)
    result = observation.fetch_fomc_dissent_analyst_topic(
        "2026-08-20",
        now=datetime(2026, 8, 20, 20, 30, 3, tzinfo=UTC),
    )

    assert result["status"] == "ok"
    assert result["price_source"] == "bid_ask_interval"
    assert "bid/ask=0.10/0.18" in result["block"]
    assert "midpoint" in result["block"]
    assert "mid" not in result["parsed_result"]["scenarios"][0]


def test_unavailable_analyst_result_suppresses_all_distribution_numbers(monkeypatch):
    envelope = observation.build_observation_envelope(
        "2026-08-20",
        _result(
            [
                _market(
                    "FAIL",
                    bid="0.10",
                    ask="0.80",
                    bid_size="2",
                    ask_size="2",
                    open_interest="99",
                    volume="9",
                )
            ]
        ),
        now=datetime(2026, 8, 20, 20, 30, 3, tzinfo=UTC),
    )
    monkeypatch.setattr(observation, "load_latest_snapshot", lambda *args: envelope)

    result = observation.fetch_fomc_dissent_analyst_topic(
        "2026-08-20",
        now=datetime(2026, 8, 20, 20, 31, tzinfo=UTC),
    )

    assert result["status"] == "unavailable"
    assert result["market_found"] is True
    assert result["raw"] is None
    assert "bid/ask=" not in result["block"]
    assert "depth=" not in result["block"]
    assert "OI=" not in result["block"]
    assert "volume24h=" not in result["block"]
    scenario = result["parsed_result"]["scenarios"][0]
    assert set(scenario) == {
        "market_ticker",
        "label",
        "active",
        "admission_pass",
        "admission_reasons",
    }


def test_stale_snapshot_is_unavailable_but_preserves_market_identity(monkeypatch):
    envelope = observation.build_observation_envelope(
        "2026-08-20",
        _result([_market("PASS", bid="0.10", ask="0.18", bid_size="8", ask_size="8")]),
        now=datetime(2026, 8, 20, 20, 30, 3, tzinfo=UTC),
    )
    monkeypatch.setattr(observation, "load_latest_snapshot", lambda *args: envelope)

    result = observation.fetch_fomc_dissent_analyst_topic(
        "2026-08-22",
        now=datetime(2026, 8, 22, 0, 31, tzinfo=UTC),
    )

    assert result["status"] == "unavailable"
    assert result["market_found"] is True
    assert result["error"]["reasons"] == ["snapshot_stale"]
    assert result["parsed_result"]["scenarios"][0]["market_ticker"] == "PASS"


def test_snapshot_is_fresh_through_exactly_26_hours_then_stale(monkeypatch):
    observed_at = datetime(2026, 8, 20, 20, 30, 3, tzinfo=UTC)
    envelope = observation.build_observation_envelope(
        "2026-08-20",
        _result([_market("PASS", bid="0.10", ask="0.18", bid_size="8", ask_size="8")]),
        now=observed_at,
    )
    monkeypatch.setattr(observation, "load_latest_snapshot", lambda *args: envelope)

    boundary = observation.fetch_fomc_dissent_analyst_topic(
        "2026-08-20", now=observed_at + timedelta(hours=26)
    )
    stale = observation.fetch_fomc_dissent_analyst_topic(
        "2026-08-20", now=observed_at + timedelta(hours=26, microseconds=1)
    )

    assert boundary["status"] == "ok"
    assert stale["status"] == "unavailable"
    assert stale["error"]["reasons"] == ["snapshot_stale"]


@pytest.mark.parametrize(
    ("bid", "ask", "expected_mid"),
    [("0", "0", Decimal("0")), ("1", "1", Decimal("1"))],
)
def test_relative_spread_is_null_at_probability_boundaries(bid, ask, expected_mid):
    envelope = observation.build_observation_envelope(
        "2026-08-20",
        _result([_market("BOUNDARY", bid=bid, ask=ask)]),
        now=datetime(2026, 8, 20, 20, 30, 3, tzinfo=UTC),
    )

    scenario = envelope["scenario_observations"][0]
    assert scenario["mid"] == expected_mid
    assert scenario["spread_rel"] is None


def test_scheduler_observes_weekend_once_inside_exact_window_without_backfill():
    written: list[dict] = []
    calls: list[tuple[str, datetime, bool]] = []
    now = [datetime(2026, 8, 22, 20, 29, tzinfo=UTC)]  # 토요일 16:29 EDT

    def fetch(snapshot_date, **kwargs):
        calls.append((snapshot_date, kwargs["now"], kwargs["force_refresh"]))
        return observation.build_observation_envelope(
            snapshot_date,
            _result(
                [_market("DISSENT-0", bid="0.10", ask="0.18")],
                fetched_at="2026-08-22T20:30:02Z",
            ),
            now=kwargs["now"],
        )

    instance = observation.FomcDissentObservationScheduler(
        now_fn=lambda: now[0],
        fetch_fn=fetch,
        exists_fn=lambda topic, day: any(
            item["topic"] == topic and item["snapshot_date_et"] == day for item in written
        ),
        store_fn=lambda envelope: (written.append(envelope) or "inserted"),
    )
    instance._tick()
    assert calls == []

    now[0] = datetime(2026, 8, 22, 20, 30, tzinfo=UTC)  # 토요일 16:30 EDT
    instance._tick()
    instance._tick()

    assert calls == [("2026-08-22", now[0], True)]
    assert len(written) == 1
    assert written[0]["topic"] == observation.OBSERVATION_TOPIC


def test_scheduler_does_not_retry_or_reconstruct_after_window():
    calls = []
    instance = observation.FomcDissentObservationScheduler(
        now_fn=lambda: datetime(2026, 8, 20, 20, 35, tzinfo=UTC),  # 16:35 EDT
        fetch_fn=lambda *args, **kwargs: calls.append((args, kwargs)),
        exists_fn=lambda topic, day: False,
        store_fn=lambda envelope: "inserted",
    )

    instance._tick()

    assert calls == []


def test_scheduler_stores_one_failure_envelope_and_does_not_retry():
    written = []
    calls = 0

    def fail(*args, **kwargs):
        nonlocal calls
        calls += 1
        raise RuntimeError("kalshi unavailable")

    instance = observation.FomcDissentObservationScheduler(
        now_fn=lambda: datetime(2026, 8, 20, 20, 31, tzinfo=UTC),
        fetch_fn=fail,
        exists_fn=lambda topic, day: False,
        store_fn=lambda envelope: (written.append(envelope) or "inserted"),
    )
    instance._tick()
    instance._tick()

    assert calls == 1
    assert len(written) == 1
    assert written[0]["status"] == "unavailable"
    assert written[0]["error"] == {"kind": "RuntimeError", "message": "kalshi unavailable"}


def test_storage_failure_does_not_escape_scheduler_tick():
    instance = observation.FomcDissentObservationScheduler(
        now_fn=lambda: datetime(2026, 8, 20, 20, 31, tzinfo=UTC),
        fetch_fn=lambda snapshot_date, **kwargs: observation.build_observation_envelope(
            snapshot_date,
            _result([_market("DISSENT-0", bid="0.10", ask="0.18")]),
            now=kwargs["now"],
        ),
        exists_fn=lambda topic, day: False,
        store_fn=lambda envelope: (_ for _ in ()).throw(OSError("disk unavailable")),
    )

    instance._tick()


def test_scheduled_time_uses_new_york_dst_and_not_process_timezone():
    summer = observation.build_observation_envelope(
        "2026-08-20",
        _result([], fetched_at="2026-08-20T20:30:00Z"),
        now=datetime(2026, 8, 20, 20, 30, tzinfo=UTC),
    )
    winter = observation.build_observation_envelope(
        "2026-01-15",
        _result([], fetched_at="2026-01-15T21:30:00Z"),
        now=datetime(2026, 1, 15, 21, 30, tzinfo=UTC),
    )

    assert summer["scheduled_for_et"] == "2026-08-20T16:30:00-04:00"
    assert winter["scheduled_for_et"] == "2026-01-15T16:30:00-05:00"
    assert summer["lateness_seconds"] == winter["lateness_seconds"] == 0.0


def test_late_observation_is_kept_but_does_not_count_for_admission():
    envelope = observation.build_observation_envelope(
        "2026-08-20",
        _result(
            [_market("DISSENT-0", bid="0.10", ask="0.18")],
            fetched_at="2026-08-20T20:35:00Z",
        ),
        now=datetime(2026, 8, 20, 20, 35, tzinfo=UTC),
    )

    assert envelope["status"] == "ok"
    assert envelope["lateness_seconds"] == 300.0
    assert envelope["valid_for_admission"] is False
    assert envelope["invalid_reasons"] == ["outside_observation_window"]


def test_observation_topic_is_not_exposed_to_snapshot_or_analyst_aggregators():
    assert observation.OBSERVATION_TOPIC not in prediction_market_snapshot_scheduler.TOPICS
    with pytest.raises(ValueError, match="unsupported prediction-market topic"):
        prediction_markets.fetch_fed_prediction_topic_snapshot(
            observation.KALSHI_INTERNAL_TOPIC,
            "2026-08-20",
            now=datetime(2026, 8, 20, 20, 30, tzinfo=UTC),
        )
