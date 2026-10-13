"""Kalshi K1~K4·K8·K12~K15 파싱/호출 계약."""

from __future__ import annotations

from datetime import UTC, datetime
from decimal import Decimal

import pytest

from service.providers.adapters import prediction_markets_kalshi as kalshi
from service.providers.adapters.source_cache import source_response_cache


NOW = datetime(2026, 8, 20, 16, tzinfo=UTC)


class _Response:
    def __init__(self, payload, status: int = 200):
        self._payload = payload
        self.status_code = status

    def raise_for_status(self):
        if self.status_code >= 400:
            raise RuntimeError(f"HTTP {self.status_code}")

    def json(self):
        return self._payload


def _market(
    ticker: str,
    *,
    subtitle: str | None = None,
    yes_sub_title: str | None = None,
    bid: str = "0.7100",
    ask: str = "0.7200",
    bid_size: str = "100.00",
    ask_size: str = "200.00",
    last: str | None = "0.7150",
    status: str = "active",
    close_time: str = "2026-09-16T17:59:00Z",
) -> dict:
    return {
        "ticker": ticker,
        "subtitle": subtitle or ticker,
        "yes_sub_title": yes_sub_title or ticker,
        "status": status,
        "close_time": close_time,
        "expected_expiration_time": "2026-09-16T18:05:00Z",
        "yes_bid_dollars": bid,
        "yes_ask_dollars": ask,
        "yes_bid_size_fp": bid_size,
        "yes_ask_size_fp": ask_size,
        "last_price_dollars": last,
        "open_interest_fp": "3247351.25",
        "volume_24h_fp": "227204.50",
        "liquidity_dollars": "0.0000",
        "expiration_time": "2099-01-01T00:00:00Z",
    }


def _event(ticker: str, strike_date: str, markets: list[dict], title: str = "Fed decision in Sep 2026?") -> dict:
    return {
        "event_ticker": ticker,
        "title": title,
        "strike_date": strike_date,
        "markets": markets,
    }


@pytest.fixture(autouse=True)
def _clear_cache(monkeypatch):
    source_response_cache.clear()
    monkeypatch.setattr(kalshi, "_utc_now", lambda: datetime(2026, 8, 20, 16, 0, 5, tzinfo=UTC))
    yield
    source_response_cache.clear()


def _reply(monkeypatch, events: list[dict]):
    monkeypatch.setattr(
        kalshi.requests,
        "get",
        lambda *args, **kwargs: _Response({"events": events, "cursor": ""}),
    )


def test_observation_topic_is_not_part_of_analyst_topic_registry():
    assert set(kalshi.ANALYST_TOPIC_SERIES) == {"next_fomc", "annual_cuts"}
    assert "_fomc_dissent_observation" not in kalshi.ANALYST_TOPIC_SERIES
    assert kalshi._topic_series("_fomc_dissent_observation") == "KXFOMCDISSENTCOUNT"


def test_size_selects_midpoint_last_and_valid_zero_price(monkeypatch):
    markets = [
        _market("H0", subtitle="Hike 0bps"),
        _market("C25", subtitle="Cut 25bps", bid="0.0000", ask="0.0100", bid_size="0.00", last="0.0100"),
        _market("C50", subtitle="Cut 50bps", bid="0.0000", ask="0.0100", bid_size="0.00", last=None),
        _market("H100", subtitle="Hike 100bps", bid="0.0000", ask="0.0000", bid_size="3.00", ask_size="4.00", last="0.0000"),
    ]
    _reply(monkeypatch, [_event("KXFEDDECISION-26SEP", "2026-09-16T18:00:00Z", markets)])

    result = kalshi.fetch_kalshi_topic("next_fomc", "2026-08-20", now=NOW)
    parsed = result["parsed_result"]
    scenarios = {scenario["ticker"]: scenario for scenario in parsed["scenarios"]}

    assert result["status"] == "incomplete"
    assert result["price_source"] == "mixed"
    assert result["degraded_price"]
    assert scenarios["H0"]["probability"] == Decimal("0.7150")
    assert scenarios["H0"]["price_source"] == "orderbook_mid"
    assert scenarios["C25"]["probability"] == Decimal("0.0100")
    assert scenarios["C25"]["price_source"] == "last_price"
    assert scenarios["H100"]["probability"] == Decimal("0.0000")
    assert parsed["missing_scenarios"] == [
        {"market_ref": "C50", "label": "Cut 50bps", "reason": "one_sided_without_last"}
    ]
    assert result["block"].index("경고: 불완전 분포") < result["block"].index("Hike 0bps")
    assert parsed["probability_sum"] is None


def test_all_unusable_children_are_unavailable_but_keep_missing_identity(monkeypatch):
    markets = [_market("C25", bid_size="0.00", ask_size="0.00")]
    _reply(monkeypatch, [_event("KXFEDDECISION-26SEP", "2026-09-16T18:00:00Z", markets)])

    result = kalshi.fetch_kalshi_topic("next_fomc", "2026-08-20", now=NOW)

    assert result["status"] == "unavailable"
    assert result["price_source"] is None
    assert result["parsed_result"]["missing_scenarios"][0]["market_ref"] == "C25"
    assert result["parsed_result"]["missing_scenarios"][0]["reason"] == "empty_book_without_last"


def test_nearest_unfinished_event_and_topic_labels_are_selected(monkeypatch):
    near = _event(
        "KXFEDDECISION-26SEP",
        "2026-09-16T18:00:00Z",
        [_market("H0", subtitle="Hike 0bps", yes_sub_title="Fed maintains rate")],
    )
    far = _event(
        "KXFEDDECISION-26OCT",
        "2026-10-28T18:00:00Z",
        [_market("FAR", subtitle="Far meeting")],
    )
    past = _event(
        "KXFEDDECISION-26JUL",
        "2026-07-29T18:00:00Z",
        [_market("PAST", close_time="2026-07-29T17:59:00Z")],
    )
    _reply(monkeypatch, [far, past, near])

    result = kalshi.fetch_kalshi_topic("next_fomc", "2026-08-20", now=NOW)

    assert result["parsed_result"]["event_ticker"] == "KXFEDDECISION-26SEP"
    assert result["parsed_result"]["scenarios"][0]["label"] == "Hike 0bps"
    assert result["parsed_result"]["scenarios"][0]["expected_expiration_time"] == "2026-09-16T18:05:00Z"
    assert "liquidity_dollars" not in result["parsed_result"]["scenarios"][0]
    assert "expiration_time" not in result["parsed_result"]["scenarios"][0]


def test_annual_cuts_uses_yes_sub_title_and_analysis_year(monkeypatch):
    events = [
        _event(
            "KXRATECUTCOUNT-27DEC31",
            "2027-12-31T15:00:00Z",
            [_market("T0-27", subtitle="0:: 0 bps", yes_sub_title="Exactly 0 cuts", close_time="2027-12-31T15:00:00Z")],
            title="Number of rate cuts in 2027?",
        ),
        _event(
            "KXRATECUTCOUNT-26DEC31",
            "2026-12-31T15:00:00Z",
            [_market("T0-26", subtitle="0:: 0 bps", yes_sub_title="Exactly 0 cuts", close_time="2026-12-31T15:00:00Z")],
            title="Number of rate cuts in 2026?",
        ),
    ]
    _reply(monkeypatch, events)

    result = kalshi.fetch_kalshi_topic("annual_cuts", "2026-08-20", now=NOW)

    assert result["parsed_result"]["event_ticker"] == "KXRATECUTCOUNT-26DEC31"
    assert result["parsed_result"]["scenarios"][0]["label"] == "Exactly 0 cuts"


def test_cursor_is_followed_and_page_cap_is_search_truncated(monkeypatch):
    calls: list[str] = []

    def two_pages(_url, *, params, timeout):
        del timeout
        cursor = str(params.get("cursor") or "")
        calls.append(cursor)
        if not cursor:
            return _Response({"events": [], "cursor": "next"})
        return _Response({"events": [_event("KXFEDDECISION-26SEP", "2026-09-16T18:00:00Z", [_market("H0")])], "cursor": ""})

    monkeypatch.setattr(kalshi.requests, "get", two_pages)
    ok = kalshi.fetch_kalshi_topic("next_fomc", "2026-08-20", now=NOW)
    assert calls == ["", "next"]
    assert ok["status"] == "ok"

    source_response_cache.clear()
    calls.clear()
    monkeypatch.setattr(
        kalshi.requests,
        "get",
        lambda _url, *, params, timeout: (calls.append(str(params.get("cursor") or "")) or _Response({"events": [], "cursor": f"c{len(calls)}"})),
    )
    truncated = kalshi.fetch_kalshi_topic("next_fomc", "2026-08-20", now=NOW)
    assert len(calls) == kalshi.MAX_PAGES
    assert truncated["status"] == "search_truncated"
    assert truncated["retryable"]


def test_429_has_limited_backoff_and_timeout_degrades(monkeypatch):
    responses = iter((_Response({}, 429), _Response({}, 429), _Response({"events": [], "cursor": ""})))
    sleeps: list[float] = []
    monkeypatch.setattr(kalshi.requests, "get", lambda *args, **kwargs: next(responses))
    monkeypatch.setattr(kalshi.time, "sleep", sleeps.append)

    result = kalshi.fetch_kalshi_topic("next_fomc", "2026-08-20", now=NOW)
    assert result["status"] == "empty"
    assert sleeps == [0.25, 0.5]

    source_response_cache.clear()
    attempts = 0

    def timeout(*args, **kwargs):
        nonlocal attempts
        attempts += 1
        raise TimeoutError("slow")

    monkeypatch.setattr(kalshi.requests, "get", timeout)
    failed = kalshi.fetch_kalshi_topic("next_fomc", "2026-08-20", now=NOW)
    assert attempts == kalshi.MAX_HTTP_ATTEMPTS
    assert failed["status"] == "unavailable"
    assert failed["retryable"]


def test_depth_skew_is_informational_and_residual_uses_quote_interval(monkeypatch):
    markets = [
        _market("H0", bid="0.7100", ask="0.7400", bid_size="4368", ask_size="122915"),
        _market("C25", bid="0.2600", ask="0.2700", bid_size="100", ask_size="100"),
    ]
    _reply(monkeypatch, [_event("KXFEDDECISION-26SEP", "2026-09-16T18:00:00Z", markets)])

    result = kalshi.fetch_kalshi_topic("next_fomc", "2026-08-20", now=NOW)
    scenarios = result["parsed_result"]["scenarios"]

    assert result["status"] == "ok"
    assert scenarios[0]["probability"] == Decimal("0.7250")
    assert scenarios[0]["depth_skew_ratio"] == Decimal("122915") / Decimal("4368")
    assert scenarios[0]["depth_skew_side"] == "ask"
    assert scenarios[0]["depth_skew"]
    assert "microprice" not in scenarios[0]
    assert result["parsed_result"]["probability_sum"] == Decimal("0.9900")
    assert result["parsed_result"]["residual"] == Decimal("-0.0100")
    assert result["parsed_result"]["residual_state"] == "within_quote_interval"
