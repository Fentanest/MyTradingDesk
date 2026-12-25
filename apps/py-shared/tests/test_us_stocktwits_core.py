from __future__ import annotations

from datetime import UTC, datetime

from mtd_shared.us_stocktwits_core import (
    StocktwitsHTTPError,
    filter_stocktwits_messages_window,
    format_stocktwits_fetch_error,
    message_record,
    render_stocktwits_messages,
    stocktwits_message_body,
    stocktwits_message_created_at,
    stocktwits_symbol,
)


def test_stocktwits_http_error_and_formatting() -> None:
    exc = StocktwitsHTTPError(403)
    assert isinstance(exc, RuntimeError)
    assert exc.code == 403
    assert str(exc) == "HTTP 403"
    assert format_stocktwits_fetch_error(exc) == (
        "<stocktwits unavailable: public StockTwits stream is currently "
        "protected by Cloudflare for this network path>"
    )
    assert format_stocktwits_fetch_error(exc, stream_name="Stocktwits") == (
        "<stocktwits unavailable: public Stocktwits stream is currently "
        "protected by Cloudflare for this network path>"
    )
    assert format_stocktwits_fetch_error(StocktwitsHTTPError(503)) == (
        "<stocktwits unavailable: HTTP 503>"
    )
    assert format_stocktwits_fetch_error(TimeoutError("slow")) == (
        "<stocktwits unavailable: TimeoutError>"
    )


def test_stocktwits_symbol_maps_crypto_and_plain_tickers() -> None:
    bases = {"BTC-USD": "BTC", "ETH-USDT": "ETH"}
    resolver = lambda ticker: bases.get(ticker)
    assert stocktwits_symbol("BTC-USD", crypto_base=resolver) == "BTC.X"
    assert stocktwits_symbol(" brk-b ", crypto_base=resolver) == "BRK-B"
    assert stocktwits_symbol("nvda") == "NVDA"


def test_stocktwits_message_helpers() -> None:
    assert stocktwits_message_created_at({"created_at": "2026-05-22T09:00:00Z"}) == datetime(
        2026,
        5,
        22,
        9,
        0,
        tzinfo=UTC,
    )
    assert stocktwits_message_created_at({"created_at": "not-a-date"}) is None
    assert stocktwits_message_created_at({}) is None
    assert stocktwits_message_created_at("bad") is None
    assert stocktwits_message_body({"body": "A &amp; B &#39;ok&#39;"}) == "A & B 'ok'"
    assert stocktwits_message_body({"body": None}) == ""
    assert stocktwits_message_body("bad") == ""


def test_filter_stocktwits_messages_window() -> None:
    messages = [
        {"id": "before", "created_at": "2026-05-19T23:59:59Z"},
        {"id": "start", "created_at": "2026-05-20T00:00:00Z"},
        {"id": "end", "created_at": "2026-05-22T23:59:59Z"},
        {"id": "after", "created_at": "2026-05-23T00:00:00Z"},
        {"id": "missing"},
    ]
    filtered = filter_stocktwits_messages_window(messages, "2026-05-20", "2026-05-22")
    assert [message["id"] for message in filtered] == ["start", "end"]
    assert filter_stocktwits_messages_window(messages, None, None) is messages
    assert filter_stocktwits_messages_window(messages, "2026-05-20", None) is messages


def test_message_record_normalizes_context_fields() -> None:
    record = message_record(
        {
            "id": 55,
            "created_at": "2026-05-22T09:00:00Z",
            "user": {"username": "alpha"},
            "entities": {"sentiment": {"basic": "Bullish"}},
            "body": "Still bullish",
        }
    )
    assert record == {
        "record_id": 55,
        "created_utc": datetime(2026, 5, 22, 9, 0, tzinfo=UTC).timestamp(),
        "created_at": "2026-05-22T09:00:00Z",
        "user": "alpha",
        "sentiment": "Bullish",
        "body": "Still bullish",
    }
    fallback = message_record({"id": [1], "user": "bad", "body": None})
    assert fallback == {
        "record_id": "",
        "created_utc": None,
        "created_at": "",
        "user": "?",
        "sentiment": None,
        "body": "",
    }
    parsed = message_record(
        {"created_at": "2026-05-22T09:00:00Z"},
        parse_timestamp=lambda value: len(str(value)),
    )
    assert parsed["created_utc"] == 20


def test_render_stocktwits_messages_normalized_and_raw() -> None:
    normalized = [
        {
            "created_at": "2026-05-22T09:00:00Z",
            "published_at": "2026-05-22T09:00:00Z",
            "user": "alpha",
            "sentiment": "Bullish",
            "body": "Line one\nLine two " + "x" * 300,
        },
        {
            "created_at": "2026-05-22T09:05:00Z",
            "published_at": "2026-05-22T09:05:00Z",
            "user": "beta",
            "sentiment": "Bearish",
            "body": "Pullback",
        },
        {
            "created_at": "2026-05-22T09:10:00Z",
            "published_at": "2026-05-22T09:10:00Z",
            "user": "gamma",
            "sentiment": None,
            "body": "Watching",
        },
    ]
    rendered = render_stocktwits_messages(normalized)
    assert "Bullish: 1 (33%)" in rendered
    assert "Bearish: 1 (33%)" in rendered
    assert "Unlabeled: 1 · Total: 3 most-recent messages" in rendered
    assert "[2026-05-22T09:00:00Z · @alpha · Bullish] Line one Line two " in rendered
    assert "…" in rendered
    assert "[2026-05-22T09:05:00Z · @beta · Bearish] Pullback" in rendered
    assert "[2026-05-22T09:10:00Z · @gamma · no-label] Watching" in rendered

    timed = render_stocktwits_messages(normalized[:1], timed=True)
    assert "[2026-05-22T09:00:00Z · @alpha · Bullish]" in timed

    raw = render_stocktwits_messages(
        [
            {
                "created_at": "2026-05-22T09:00:00Z",
                "body": "A &amp; B",
                "user": {"username": "raw_user"},
                "entities": {"sentiment": {"basic": "Bullish"}},
            }
        ],
        raw=True,
    )
    assert "Bullish: 1 (100%)" in raw
    assert "[2026-05-22T09:00:00Z · @raw_user · Bullish] A & B" in raw
    assert render_stocktwits_messages([], raw=True) == (
        "Bullish: 0 (0%) · Bearish: 0 (0%) · Unlabeled: 0 · Total: 0 most-recent messages\n\n"
    )
