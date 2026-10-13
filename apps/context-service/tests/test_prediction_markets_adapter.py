from __future__ import annotations

import json
from datetime import UTC, datetime

import pytest

from service.providers.adapters import prediction_markets as pm
from service.providers.adapters.source_cache import source_response_cache


class _Response:
    def __init__(self, payload, status: int = 200):
        self.payload = payload
        self.status_code = status

    def raise_for_status(self):
        if self.status_code >= 400:
            raise RuntimeError(f"HTTP {self.status_code}")

    def json(self):
        return self.payload


def _market(label: str, probability: float, token: str) -> dict:
    return {
        "id": token,
        "question": label,
        "groupItemTitle": label,
        "outcomes": json.dumps(["Yes", "No"]),
        "outcomePrices": json.dumps([str(probability), str(1 - probability)]),
        "clobTokenIds": json.dumps([token, f"{token}-no"]),
        "spread": 0.01,
        "liquidityNum": 1000,
        "volume24hr": 500,
    }


def test_gamma_price_priority_enforces_spread_and_finite_range():
    tight = _market("Cut 25bps", 0.41, "tight")
    tight.update({"bestBid": "0.40", "bestAsk": "0.44", "lastTradePrice": "0.42"})
    wide = _market("Hold", 0.61, "wide")
    wide.update({"bestBid": "0.30", "bestAsk": "0.50", "lastTradePrice": "0.39"})
    invalid = _market("Hike 25bps", 0.09, "invalid")
    invalid.update({"bestBid": "NaN", "bestAsk": "Infinity", "lastTradePrice": None})

    tight_parsed, _ = pm._parse_polymarket_market(tight, 0)
    wide_parsed, _ = pm._parse_polymarket_market(wide, 1)
    invalid_parsed, _ = pm._parse_polymarket_market(invalid, 2)

    assert tight_parsed["gamma_derived_probability"] == pytest.approx(0.42)
    assert tight_parsed["gamma_price_source"] == "gamma_bbo_mid"
    assert tight_parsed["gamma_quality"]["spread_limit"] == 0.10
    assert wide_parsed["gamma_derived_probability"] == pytest.approx(0.39)
    assert wide_parsed["gamma_price_source"] == "gamma_last_trade"
    assert invalid_parsed["gamma_derived_probability"] == pytest.approx(0.09)
    assert invalid_parsed["gamma_price_source"] == "gamma_outcome_price"


def test_gamma_bbo_remains_usable_without_clob_token_mapping():
    market = _market("Hold", 0.50, "token")
    market["clobTokenIds"] = "[]"
    market.update({"bestBid": "0.47", "bestAsk": "0.51"})

    parsed, missing = pm._parse_polymarket_market(market, 0)

    assert missing is None
    assert parsed["token_id"] == ""
    assert parsed["gamma_derived_probability"] == pytest.approx(0.49)


def _event(topic: str, markets: list[dict]) -> dict:
    title = "Fed Decision in September?" if topic == "next_fomc" else "How many Fed rate cuts in 2026?"
    return {
        "id": topic,
        "title": title,
        "closed": False,
        "archived": False,
        "active": True,
        "endDate": "2026-12-31T23:00:00Z",
        "markets": markets,
    }


@pytest.fixture(autouse=True)
def _clear_source_cache(monkeypatch):
    source_response_cache.clear()
    pm._reset_polymarket_circuit_for_tests()
    monkeypatch.setattr(
        pm.kalshi,
        "fetch_kalshi_topic",
        lambda *args, **kwargs: {
            "venue": "kalshi",
            "status": "empty",
            "price_source": None,
            "degraded_price": False,
            "retryable": False,
            "block": "- 상태: empty",
            "fetched_at": None,
            "raw": None,
            "parsed_result": None,
            "error": None,
        },
    )
    yield
    source_response_cache.clear()
    pm._reset_polymarket_circuit_for_tests()


def test_date_guard_happens_before_any_network_or_cache(monkeypatch):
    calls = []
    monkeypatch.setattr(
        pm.requests,
        "get",
        lambda *a, **k: (calls.append(k["params"]["q"]) or _Response({"events": [], "pagination": {"hasMore": False}})),
    )
    monkeypatch.setattr(pm.requests, "post", lambda *a, **k: pytest.fail("CLOB called without an event"))
    now = datetime(2026, 8, 20, 1, 0, tzinfo=UTC)  # 2026-08-19 ET, 08-20 KST

    us = pm.fetch_fed_prediction_markets("us", "2026-08-20", now=now)
    assert calls == []
    kr = pm.fetch_fed_prediction_markets("kr", "2026-08-20", now=now)
    historical = pm.fetch_fed_prediction_markets("us", "2026-08-18", now=now)

    assert us.status == "future_unavailable"
    assert kr.status == "empty"
    assert historical.status == "historical_unavailable"
    assert calls == ["Fed Decision", "Fed rate cuts"]
    assert all(value["price_source"] is None for value in us.metadata["topics"].values())


def test_two_topics_use_one_gamma_and_one_clob_call_each_and_keep_residual(monkeypatch):
    calls = {"get": 0, "post": 0}
    markets = [_market(str(index), probability, f"t{index}") for index, probability in enumerate([0.715, 0.0125, 0.275, 0.0035, 0.0025])]

    def fake_get(_url, *, params, timeout):
        calls["get"] += 1
        topic = "next_fomc" if params["q"] == "Fed Decision" else "annual_cuts"
        return _Response({"events": [_event(topic, markets)], "pagination": {"hasMore": False}})

    def fake_post(_url, *, json, timeout):
        calls["post"] += 1
        return _Response({row["token_id"]: {"mid": next(m["outcomePrices"] for m in [])} for row in json})

    # CLOB fixtures use the same five values; mapping is token-keyed and batch-only.
    values = {f"t{index}": value for index, value in enumerate([0.715, 0.0135, 0.275, 0.0035, 0.0025])}
    monkeypatch.setattr(pm.requests, "get", fake_get)
    monkeypatch.setattr(pm.requests, "post", lambda _url, *, json, timeout: (calls.__setitem__("post", calls["post"] + 1) or _Response({row["token_id"]: values[row["token_id"]] for row in json})))

    result = pm.fetch_fed_prediction_markets(
        "us", "2026-08-20", now=datetime(2026, 8, 20, 16, tzinfo=UTC)
    )

    assert result.status == "ok"
    assert calls == {"get": 2, "post": 2}
    topic = result.metadata["topics"]["next_fomc"]
    assert topic["price_source"] == "clob"
    parsed = topic["venues"]["polymarket"]["parsed_result"]
    assert parsed["probability_sum"] == pytest.approx(1.0095)
    assert parsed["residual"] == pytest.approx(0.0095)
    assert "비정규화" in topic["block"]


def test_optional_clob_token_shape_does_not_discard_usable_gamma_market(monkeypatch):
    valid = _market("hold", 0.7, "hold")
    invalid = _market("cut", 0.3, "cut")
    invalid["clobTokenIds"] = json.dumps(["cut"])
    monkeypatch.setattr(
        pm.requests,
        "get",
        lambda _url, *, params, timeout: _Response(
            {"events": [_event("next_fomc" if params["q"] == "Fed Decision" else "annual_cuts", [valid, invalid])], "pagination": {"hasMore": False}}
        ),
    )
    monkeypatch.setattr(pm.requests, "post", lambda _url, *, json, timeout: _Response({}))

    result = pm.fetch_fed_prediction_markets(
        "us", "2026-08-20", now=datetime(2026, 8, 20, 16, tzinfo=UTC)
    )
    topic = result.metadata["topics"]["next_fomc"]
    assert topic["status"] == "ok"
    assert topic["price_source"] == "gamma_only"
    parsed = topic["venues"]["polymarket"]["parsed_result"]
    assert topic["venues"]["polymarket"]["degraded_price"] is True
    assert parsed["probability_sum"] == pytest.approx(1.0)
    assert parsed["residual"] == pytest.approx(0.0)
    assert parsed["missing_scenarios"] == []


def test_three_page_cap_is_search_truncated(monkeypatch):
    calls = []
    monkeypatch.setattr(
        pm.requests,
        "get",
        lambda _url, *, params, timeout: (calls.append(params["page"]) or _Response({"events": [], "pagination": {"hasMore": True}})),
    )
    result = pm.fetch_fed_prediction_markets(
        "us", "2026-08-20", now=datetime(2026, 8, 20, 16, tzinfo=UTC)
    )
    assert calls == [1, 2, 3, 1, 2, 3]
    assert result.status == "unavailable"
    assert {
        result.metadata["topics"][topic]["status"] for topic in ("next_fomc", "annual_cuts")
    } == {"search_truncated"}
    assert result.metadata["topics"]["fomc_dissent"]["status"] == "unavailable"


def test_search_stops_on_first_valid_page_even_when_more_results_exist(monkeypatch):
    calls = []

    def fake_get(_url, *, params, timeout):
        calls.append((params["q"], params["page"]))
        topic = "next_fomc" if params["q"] == "Fed Decision" else "annual_cuts"
        return _Response({"events": [_event(topic, [_market("hold", 1.0, topic)])], "pagination": {"hasMore": True}})

    monkeypatch.setattr(pm.requests, "get", fake_get)
    monkeypatch.setattr(pm.requests, "post", lambda _url, *, json, timeout: _Response({row["token_id"]: 1.0 for row in json}))

    pm.fetch_fed_prediction_markets("us", "2026-08-20", now=datetime(2026, 8, 20, 16, tzinfo=UTC))

    assert calls == [("Fed Decision", 1), ("Fed rate cuts", 1)]


def test_search_follows_has_more_until_candidate_on_second_page(monkeypatch):
    calls = []

    def fake_get(_url, *, params, timeout):
        calls.append(params["page"])
        if params["page"] == 1:
            return _Response({"events": [], "pagination": {"hasMore": True}})
        return _Response({"events": [_event("next_fomc", [_market("hold", 1.0, "hold")])], "pagination": {"hasMore": True}})

    monkeypatch.setattr(pm.requests, "get", fake_get)
    pages = pm._fetch_gamma_pages(
        "Fed Decision",
        "next_fomc",
        2026,
        datetime(2026, 8, 20, 16, tzinfo=UTC),
        force_refresh=False,
    )

    assert calls == [1, 2]
    assert len(pages) == 2


def test_cached_partial_search_uses_private_refresh_signal():
    event, status = pm._choose_event(
        [{"events": [], "pagination": {"hasMore": True}}],
        "next_fomc",
        2026,
        datetime(2026, 8, 20, 16, tzinfo=UTC),
    )

    assert event is None
    assert status == "refresh_required"
    assert status != "search_truncated"


def test_all_invalid_markets_return_unavailable_without_price_source(monkeypatch):
    invalid = _market("hold", 1.0, "hold")
    invalid["outcomes"] = json.dumps(["Yes"])
    monkeypatch.setattr(
        pm.requests,
        "get",
        lambda _url, *, params, timeout: _Response(
            {"events": [_event("next_fomc" if params["q"] == "Fed Decision" else "annual_cuts", [invalid])], "pagination": {"hasMore": False}}
        ),
    )
    monkeypatch.setattr(pm.requests, "post", lambda *args, **kwargs: pytest.fail("no valid token may reach CLOB"))

    result = pm.fetch_fed_prediction_markets("us", "2026-08-20", now=datetime(2026, 8, 20, 16, tzinfo=UTC))

    assert result.status == "unavailable"
    assert all(topic["status"] == "unavailable" for topic in result.metadata["topics"].values())
    assert all(topic["price_source"] is None for topic in result.metadata["topics"].values())


@pytest.mark.parametrize(
    "statuses, expected",
    [
        (("ok", "ok"), "ok"),
        (("empty", "empty"), "empty"),
        (("ok", "unavailable"), "partial"),
        (("empty", "search_truncated"), "partial"),
        (("incomplete", "unavailable"), "partial"),
        (("unavailable", "search_truncated"), "unavailable"),
    ],
)
def test_block_status_aggregation_contract(statuses, expected):
    topics = {str(index): {"status": status} for index, status in enumerate(statuses)}
    assert pm._aggregate_status(topics) == expected


def test_market_today_uses_zoneinfo_across_dst_and_market_axes():
    winter = datetime(2026, 1, 15, 13, 30, tzinfo=UTC)
    summer = datetime(2026, 8, 20, 13, 30, tzinfo=UTC)
    transition = datetime(2026, 11, 1, 5, 30, tzinfo=UTC)

    assert pm._market_today("us", winter) == "2026-01-15"
    assert pm._market_today("us", summer) == "2026-08-20"
    assert pm._market_today("us", transition) == "2026-11-01"
    assert pm._market_today("kr", datetime(2026, 8, 20, 1, tzinfo=UTC)) == "2026-08-20"


def test_raw_responses_are_cached_but_rendering_is_rebuilt(monkeypatch):
    calls = {"get": 0, "post": 0}

    def fake_get(_url, *, params, timeout):
        calls["get"] += 1
        topic = "next_fomc" if params["q"] == "Fed Decision" else "annual_cuts"
        return _Response({"events": [_event(topic, [_market("hold", 1.0, topic)])], "pagination": {"hasMore": False}})

    def fake_post(_url, *, json, timeout):
        calls["post"] += 1
        return _Response({row["token_id"]: 1.0 for row in json})

    monkeypatch.setattr(pm.requests, "get", fake_get)
    monkeypatch.setattr(pm.requests, "post", fake_post)
    now = datetime(2026, 8, 20, 16, tzinfo=UTC)

    first = pm.fetch_fed_prediction_markets("us", "2026-08-20", now=now)
    second = pm.fetch_fed_prediction_markets("us", "2026-08-20", now=now)

    assert calls == {"get": 2, "post": 2}
    assert first is not second
    assert first.metadata is not second.metadata


def test_clob_cache_identity_contains_event_and_token_set(monkeypatch):
    calls = []

    def fake_post(_url, *, json, timeout):
        calls.append(tuple(row["token_id"] for row in json))
        return _Response({row["token_id"]: 0.5 for row in json})

    monkeypatch.setattr(pm.requests, "post", fake_post)
    pm._fetch_midpoints("event-a", ["same-token"], force_refresh=False)
    pm._fetch_midpoints("event-a", ["same-token"], force_refresh=False)
    pm._fetch_midpoints("event-b", ["same-token"], force_refresh=False)
    pm._fetch_midpoints("event-b", ["new-token"], force_refresh=False)

    assert calls == [("same-token",), ("same-token",), ("new-token",)]


@pytest.mark.parametrize(
    "payload",
    (
        {"zero-token": 0},
        {"zero-token": {"mid": 0}},
        [{"token_id": "zero-token", "mid": 0}],
    ),
)
def test_midpoint_map_preserves_numeric_zero_across_supported_shapes(payload):
    assert pm._midpoint_map(payload) == {"zero-token": 0.0}
