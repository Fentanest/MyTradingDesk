from __future__ import annotations

import json
from concurrent.futures import ThreadPoolExecutor
from datetime import UTC, datetime

import pytest

from service import prediction_market_snapshot_scheduler as scheduler
from service import prediction_market_snapshot_store as store


def test_file_fallback_is_immutable_and_keeps_first_value(tmp_path, monkeypatch):
    monkeypatch.setattr(store, "get_settings", lambda: type("S", (), {"data_root": str(tmp_path)})())
    monkeypatch.setattr(store.db, "insert_prediction_market_snapshot", lambda envelope: "unavailable")
    first = {"topic": "next_fomc", "snapshot_date_et": "2026-08-20", "status": "ok", "value": 1}
    second = {**first, "value": 2}

    assert store.store_snapshot(first) == "inserted"
    assert store.store_snapshot(second) == "exists"
    assert json.loads(store.snapshot_path("next_fomc", "2026-08-20").read_text())["value"] == 1
    assert not list(store.snapshot_path("next_fomc", "2026-08-20").parent.glob("*.tmp"))


def test_scheduler_runs_two_topics_on_weekend_without_bundle_registration():
    written = []
    calls = []

    def fetch(topic, snapshot_date, **kwargs):
        calls.append((topic, snapshot_date, kwargs["force_refresh"]))
        return {"status": "ok", "price_source": "clob", "fetched_at": "2026-08-22T20:30:00Z", "raw": {}, "parsed_result": {}}

    instance = scheduler.PredictionMarketSnapshotScheduler(
        now_fn=lambda: datetime(2026, 8, 22, 20, 31, tzinfo=UTC),  # Saturday 16:31 ET
        fetch_fn=fetch,
        exists_fn=lambda topic, day: False,
        store_fn=lambda envelope: (written.append(envelope) or "inserted"),
    )
    instance._tick()

    assert {item["topic"] for item in written} == {"next_fomc", "annual_cuts"}
    assert all(item["attempt_count"] == 1 for item in written)
    assert calls == [
        ("next_fomc", "2026-08-22", True),
        ("annual_cuts", "2026-08-22", True),
    ]


def test_scheduler_retries_bad_topic_three_total_attempts():
    written = []
    counts = {"next_fomc": 0, "annual_cuts": 0}

    def fetch(topic, snapshot_date, **kwargs):
        counts[topic] += 1
        if topic == "annual_cuts":
            return {"status": "ok", "price_source": "clob", "raw": {}, "parsed_result": {}}
        return {"status": "ok", "price_source": "gamma_only", "raw": {}, "parsed_result": {}}

    instance = scheduler.PredictionMarketSnapshotScheduler(
        now_fn=lambda: datetime(2026, 8, 20, 21, 31, tzinfo=UTC),  # 17:31 ET
        fetch_fn=fetch,
        exists_fn=lambda topic, day: any(item["topic"] == topic for item in written),
        store_fn=lambda envelope: (written.append(envelope) or "inserted"),
    )
    instance._tick()
    assert counts == {"next_fomc": 3, "annual_cuts": 1}
    assert next(item for item in written if item["topic"] == "next_fomc")["attempt_count"] == 3


def test_file_fallback_two_writers_keep_one_complete_value(tmp_path, monkeypatch):
    monkeypatch.setattr(store, "get_settings", lambda: type("S", (), {"data_root": str(tmp_path)})())
    envelopes = [
        {"topic": "next_fomc", "snapshot_date_et": "2026-08-21", "status": "ok", "value": value}
        for value in (1, 2)
    ]

    with ThreadPoolExecutor(max_workers=2) as executor:
        outcomes = list(executor.map(store.store_snapshot_file, envelopes))

    assert sorted(outcomes) == ["exists", "inserted"]
    stored = json.loads(store.snapshot_path("next_fomc", "2026-08-21").read_text())
    assert stored["value"] in {1, 2}
    assert not list(store.snapshot_path("next_fomc", "2026-08-21").parent.glob(".*.tmp"))


def test_file_fallback_does_not_publish_partial_json_and_cleans_temp(tmp_path, monkeypatch):
    monkeypatch.setattr(store, "get_settings", lambda: type("S", (), {"data_root": str(tmp_path)})())
    envelope = {"topic": "annual_cuts", "snapshot_date_et": "2026-08-21", "status": "ok"}
    monkeypatch.setattr(store.json, "dump", lambda *args, **kwargs: (_ for _ in ()).throw(OSError("disk full")))

    with pytest.raises(OSError, match="disk full"):
        store.store_snapshot_file(envelope)

    final = store.snapshot_path("annual_cuts", "2026-08-21")
    assert not final.exists()
    assert not list(final.parent.glob(".*.tmp"))


def test_scheduler_records_third_failure_instead_of_leaving_blank():
    written = []
    counts = {topic: 0 for topic in scheduler.TOPICS}

    def fetch(topic, snapshot_date, **kwargs):
        counts[topic] += 1
        raise RuntimeError("api down")

    instance = scheduler.PredictionMarketSnapshotScheduler(
        now_fn=lambda: datetime(2026, 8, 20, 21, 31, tzinfo=UTC),
        fetch_fn=fetch,
        exists_fn=lambda topic, day: any(item["topic"] == topic and item["snapshot_date_et"] == day for item in written),
        store_fn=lambda envelope: (written.append(envelope) or "inserted"),
    )
    instance._tick()

    assert counts == {"next_fomc": 3, "annual_cuts": 3}
    assert all(item["attempt_count"] == 3 and item["status"] == "unavailable" for item in written)
    assert all(item["error"]["message"] == "api down" for item in written)


def test_restart_audits_prior_six_days_but_only_fetches_today():
    checked = []
    fetched = []
    written = []

    def exists(topic, day):
        checked.append((topic, day))
        return False

    def fetch(topic, day, **kwargs):
        fetched.append((topic, day))
        return {"status": "ok", "price_source": "clob", "raw": {}, "parsed_result": {}}

    instance = scheduler.PredictionMarketSnapshotScheduler(
        now_fn=lambda: datetime(2026, 8, 20, 20, 31, tzinfo=UTC),
        fetch_fn=fetch,
        exists_fn=exists,
        store_fn=lambda envelope: (written.append(envelope) or "inserted"),
    )
    instance._tick()

    prior_days = {day for _topic, day in checked if day != "2026-08-20"}
    assert len(prior_days) == 6
    assert fetched == [("next_fomc", "2026-08-20"), ("annual_cuts", "2026-08-20")]


def test_scheduler_waits_until_1630_et_in_winter():
    calls = []
    current = [datetime(2026, 1, 15, 21, 29, tzinfo=UTC)]  # 16:29 EST
    instance = scheduler.PredictionMarketSnapshotScheduler(
        now_fn=lambda: current[0],
        fetch_fn=lambda topic, day, **kwargs: (calls.append((topic, day)) or {"status": "ok", "price_source": "clob"}),
        exists_fn=lambda topic, day: False,
        store_fn=lambda envelope: "inserted",
    )
    instance._tick()
    assert calls == []

    current[0] = datetime(2026, 1, 15, 21, 30, tzinfo=UTC)  # 16:30 EST
    instance._tick()
    assert calls == [("next_fomc", "2026-01-15"), ("annual_cuts", "2026-01-15")]


def _dual_topic_result(*, polymarket_retryable: bool, polymarket_degraded: bool, polymarket_status: str = "ok"):
    venues = {
        "kalshi": {
            "status": "ok",
            "price_source": "orderbook_mid",
            "degraded_price": False,
            "retryable": False,
            "fetched_at": "2026-08-20T20:30:01Z",
            "retry_attempts": [{"status": "ok"}],
        },
        "polymarket": {
            "status": polymarket_status,
            "price_source": "gamma_only" if polymarket_degraded else None,
            "degraded_price": polymarket_degraded,
            "retryable": polymarket_retryable,
            "fetched_at": "2026-08-20T20:30:02Z" if polymarket_status == "ok" else None,
            "retry_attempts": [{"status": polymarket_status}],
        },
    }
    return {
        "status": "ok",
        "selected_venue": "kalshi",
        "price_source": "orderbook_mid",
        "degraded_price": False,
        "fetched_at": "2026-08-20T20:30:01Z",
        "venues": venues,
        "raw": {"venues": {"kalshi": {"event": 1}, "polymarket": {"event": 2}}},
        "parsed_result": {"venues": {"kalshi": {"scenarios": []}, "polymarket": {"scenarios": []}}},
        "comparison": {
            "status": "disabled",
            "reason": "settlement_unverified",
            "pairs": [],
        },
        "error": None,
    }


def test_snapshot_v2_keeps_both_venues_and_snapshot_degraded_axis():
    result = _dual_topic_result(polymarket_retryable=True, polymarket_degraded=True)

    envelope = scheduler.PredictionMarketSnapshotScheduler._envelope(
        "next_fomc", "2026-08-20", 2, result
    )

    assert envelope["schema_version"] == 2
    assert envelope["price_source"] == "orderbook_mid"
    assert envelope["degraded_price"] is True
    assert set(envelope["raw"]["venues"]) == {"kalshi", "polymarket"}
    assert set(envelope["parsed_result"]["venues"]) == {"kalshi", "polymarket"}
    assert set(envelope["retry_attempts"]) == {"kalshi", "polymarket"}
    assert "observed_at" not in envelope
    assert envelope["comparison"]["status"] == "disabled"
    assert envelope["comparison"]["pairs"] == []


def test_scheduler_refreshes_only_retryable_venue_after_initial_fetch():
    written = []
    refreshes = []

    def fetch(topic, day, **kwargs):
        del topic, day
        refreshes.append(kwargs.get("refresh_venues"))
        return _dual_topic_result(polymarket_retryable=True, polymarket_degraded=True)

    instance = scheduler.PredictionMarketSnapshotScheduler(
        now_fn=lambda: datetime(2026, 8, 20, 21, 31, tzinfo=UTC),
        fetch_fn=fetch,
        exists_fn=lambda topic, day: any(item["topic"] == topic for item in written),
        store_fn=lambda envelope: (written.append(envelope) or "inserted"),
    )
    instance._tick()

    assert refreshes == [None, {"polymarket"}, {"polymarket"}, None, {"polymarket"}, {"polymarket"}]
    assert all(item["attempt_count"] == 3 for item in written)


def test_legal_451_is_final_for_the_day_and_does_not_trigger_retry():
    written = []
    calls = []

    def fetch(topic, day, **kwargs):
        calls.append((topic, kwargs.get("refresh_venues")))
        return _dual_topic_result(
            polymarket_retryable=False,
            polymarket_degraded=False,
            polymarket_status="unavailable",
        )

    instance = scheduler.PredictionMarketSnapshotScheduler(
        now_fn=lambda: datetime(2026, 8, 20, 21, 31, tzinfo=UTC),
        fetch_fn=fetch,
        exists_fn=lambda topic, day: any(item["topic"] == topic for item in written),
        store_fn=lambda envelope: (written.append(envelope) or "inserted"),
    )
    instance._tick()

    assert calls == [("next_fomc", None), ("annual_cuts", None)]
    assert len(written) == 2
    assert all(item["attempt_count"] == 1 for item in written)
