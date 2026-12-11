from __future__ import annotations

import importlib.util
import json
import re
from pathlib import Path

import shlex

ROOT = Path(__file__).resolve().parents[2]


def _observer_module():
    path = ROOT / "scripts/observe-ls-live-gates.py"
    spec = importlib.util.spec_from_file_location("observe_ls_live_gates", path)
    assert spec is not None and spec.loader is not None
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def test_nqes_observer_preserves_direct_and_gateway_error_shapes():
    observer = _observer_module()

    assert observer.response_error({"error": "direct failure"}) == "direct failure"
    assert (
        observer.response_error({"status": "error", "message": "gateway failure"})
        == "gateway failure"
    )
    assert observer.response_error(["unexpected"]) == "non_object_response"


def test_nqes_observer_bounds_diagnostic_error_text():
    observer = _observer_module()

    assert observer.response_error({"message": "x" * 1001}) == "x" * 1000


def test_retired_nqes_timer_is_network_free_but_manual_diagnostic_is_preserved():
    observer = _observer_module()

    assert observer.retired_nqes_timer(object()) == 75
    source = (ROOT / "scripts/observe-ls-live-gates.py").read_text(encoding="utf-8")
    service = (
        ROOT / "ops/systemd/mytradingdesk-ls-nqes-live@.service"
    ).read_text(encoding="utf-8")
    main = source.split("def main()", 1)[1]
    assert '"nqes": retired_nqes_timer' in main
    assert '"nqes-diagnostic": observe_nqes' in main
    assert any(
        shlex.split(line.partition("=")[2])[-2:] == [
            "scripts/observe-ls-live-gates.py", "nqes-diagnostic"
        ]
        for line in service.splitlines() if re.match(r"\s*ExecStart\s*=", line)
    )


def _nasdaq_manifests():
    main = [
        {"symbol": "AAPL", "exchange": "NAS", "exchcd": "82"},
        {"symbol": "IBM", "exchange": "NYS", "exchcd": "81"},
        {"symbol": "NVDA", "exchange": "NAS", "exchcd": "82"},
        {"symbol": "SPY", "exchange": "AMS", "exchcd": "81"},
        {"symbol": "VOO", "exchange": "AMS", "exchcd": "81"},
        {"symbol": "BRK.B", "exchange": "NYS", "exchcd": "81"},
        {"symbol": "ROUTEMISMATCH", "exchange": "NYS", "exchcd": "81"},
        {"symbol": "NOLISTING", "exchange": "NAS", "exchcd": "82"},
    ]
    shadow = {
        "symbols": [
            {"symbol": "AAPL", "listing_exchange": "NASDAQ", "broker_market": "NAS", "ls_exchcd": "82"},
            {"symbol": "IBM", "listing_exchange": "NYSE", "broker_market": "NYS", "ls_exchcd": "81"},
            {"symbol": "NVDA", "listing_exchange": "NASDAQ", "broker_market": "NAS", "ls_exchcd": "82"},
            {"symbol": "SPY", "listing_exchange": "NYSE_ARCA", "broker_market": "AMS", "ls_exchcd": "81"},
            {"symbol": "VOO", "listing_exchange": "NYSE_ARCA", "broker_market": "AMS", "ls_exchcd": "81"},
            {"symbol": "IEXG", "listing_exchange": "NYSE_ARCA", "broker_market": "AMS", "ls_exchcd": "81"},
            {"symbol": "ROUTEMISMATCH", "listing_exchange": "NYSE", "broker_market": "NAS", "ls_exchcd": "82"},
            {"symbol": "NOLISTING", "listing_exchange": "", "broker_market": "NAS", "ls_exchcd": "82"},
        ]
    }
    return main, shadow


def test_nasdaq_observer_uses_checked_in_trade_event_and_manifest_intersection():
    observer = _observer_module()
    contract = json.loads(observer.MARKET_EVENT_CONTRACT.read_text(encoding="utf-8"))
    main, shadow = _nasdaq_manifests()

    index = observer.nasdaq_manifest_index(main, shadow)

    assert contract["events"]["trade"]["kind"] == "trade"
    assert contract["nasdaq_observer"]["required_listing_exchanges"] == [
        "NASDAQ",
        "NYSE",
        "NYSE_ARCA",
    ]
    assert "expected_symbols" not in contract["nasdaq_observer"]
    assert sorted(index) == ["AAPL", "IBM", "NVDA", "SPY", "VOO"]
    assert index["AAPL"]["expected_redis_market"] == "us-nasdaq"
    assert index["IBM"]["expected_redis_market"] == "us-nyse"
    assert index["SPY"]["expected_redis_market"] == "us-amex"


def test_nasdaq_listing_coverage_requires_one_capture_per_listing_exchange():
    observer = _observer_module()
    main, shadow = _nasdaq_manifests()
    index = observer.nasdaq_manifest_index(main, shadow)
    required = ["NASDAQ", "NYSE", "NYSE_ARCA"]
    captured = {
        "SPY": {"market": "us-amex"},
        "AAPL": {"market": "us-nasdaq"},
        "IBM": {"market": "us-nyse"},
    }

    status, satisfied, pending = observer.nasdaq_listing_coverage(
        required, index, captured
    )

    assert status == "complete"
    assert satisfied == required
    assert pending == []

    status, satisfied, pending = observer.nasdaq_listing_coverage(
        required, index, {symbol: value for symbol, value in captured.items() if symbol != "SPY"}
    )

    assert status == "retry_next_us_session"
    assert pending == ["NYSE_ARCA"]


def test_nasdaq_listing_coverage_rejects_out_of_index_and_market_mismatch():
    observer = _observer_module()
    main, shadow = _nasdaq_manifests()
    index = observer.nasdaq_manifest_index(main, shadow)
    required = ["NASDAQ", "NYSE", "NYSE_ARCA"]

    captured = {
        "BRK.B": {"market": "us-nyse"},
        "IEXG": {"market": "us-amex"},
        "ROUTEMISMATCH": {"market": "us-nasdaq"},
        "SPY": {"market": "us-nyse"},
    }

    status, satisfied, pending = observer.nasdaq_listing_coverage(
        required, index, captured
    )

    assert status == "retry_next_us_session"
    assert satisfied == []
    assert pending == required


def test_nasdaq_previous_capture_reuse_keeps_live_capture_schema():
    observer = _observer_module()
    main, shadow = _nasdaq_manifests()
    index = observer.nasdaq_manifest_index(main, shadow)
    previous = {
        "schema_version": 2,
        "captured": {
            "spy": {
                "market": "us-amex",
                "price": 1.5,
                "session_code": "regular",
                "observed_at": "2026-12-10T00:00:00Z",
            },
            "AAPL": {"market": "us-nyse", "price": 2.0},
        },
    }

    captures = observer.validated_previous_captures(previous, index)

    assert set(captures) == {"SPY"}
    assert captures["SPY"] == {
        "observed_at": "2026-12-10T00:00:00Z",
        "listing_exchange": "NYSE_ARCA",
        "broker_market": "AMS",
        "ls_exchcd": "81",
        "market": "us-amex",
        "price": 1.5,
        "session_code": "regular",
    }
    assert "expected_redis_market" not in captures["SPY"]


def test_nasdaq_terminal_evidence_requires_capture_or_explicit_reject():
    observer = _observer_module()

    ack = {"kind": "subscription_ack", "response_code": "00000"}
    reject = {"kind": "subscription_reject", "response_code": "99999"}

    assert not observer.explicit_reject(ack, "subscription_reject")
    assert observer.explicit_reject(reject, "subscription_reject")
    assert not observer.explicit_reject(
        {"kind": "subscription_reject", "response_code": ""}, "subscription_reject"
    )
    assert not observer.explicit_reject(
        {"kind": "subscription_reject", "response_code": "00000"},
        "subscription_reject",
    )


def test_nqes_account_identity_accepts_success_and_standard_error_envelopes():
    observer = _observer_module()
    account = {
        "present": True,
        "length": 11,
        "suffix4": "8901",
        "redacted_characters": 7,
    }

    assert (
        observer.account_identity_from_response(
            {"credential_identity": {"account_identifier": account}}
        )
        == account
    )
    assert (
        observer.account_identity_from_response(
            {"details": {"credential_identity": {"account_identifier": account}}}
        )
        == account
    )
    assert observer.account_identity_from_response({"error": "unavailable"}) is None
