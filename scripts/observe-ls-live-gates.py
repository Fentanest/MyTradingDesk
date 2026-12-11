#!/usr/bin/env python3
"""Bounded, restart-safe observers for the remaining LS live-session gates.

The Nasdaq mode only consumes Redis pub/sub emitted by the already running
feed.  It does not register an extra LS subscription or make REST requests.
The old scheduled ``nqes`` and ``investor`` modes are retired and always exit
before network access (the feed no longer registers LS BMT/UBT/NBT — U20).
The preserved LS observer is available only through the explicit
``nqes-diagnostic`` mode; its proxy remains behind the coordinator.

P1 Track B conclusions: Nasdaq events follow the checked-in ``kind="trade"``
contract and the main/shadow listing-routing index; the old ``trade_tick`` plus
IEX/BRK.B category gate is rejected. o3101 keeps the reserved empty ``gubun``
because the LS field spec publishes no enumerated value, and records response
shape plus non-secret credential identity on the next scheduled call.
"""

from __future__ import annotations

import argparse
import json
import os
import select
import socket
import tempfile
import time
import urllib.error
import urllib.request
from datetime import UTC, datetime
from pathlib import Path
from typing import Any
from zoneinfo import ZoneInfo

ROOT = Path(__file__).resolve().parents[1]
DIAGNOSTICS = ROOT / "data/diagnostics/operations"
MARKET_EVENT_CONTRACT = (
    ROOT / "apps/open-trading-api/contracts/ls-market-event-contract.json"
)
KST = ZoneInfo("Asia/Seoul")


def atomic_json(path: Path, payload: dict[str, Any]) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    fd, raw = tempfile.mkstemp(prefix=f".{path.name}.", dir=path.parent)
    try:
        with os.fdopen(fd, "w", encoding="utf-8") as handle:
            json.dump(
                payload, handle, ensure_ascii=False, sort_keys=True, allow_nan=False
            )
            handle.write("\n")
            handle.flush()
            os.fsync(handle.fileno())
        os.replace(raw, path)
    finally:
        if os.path.exists(raw):
            os.unlink(raw)


def read_json(path: Path, default: Any) -> Any:
    try:
        return json.loads(path.read_text(encoding="utf-8"))
    except (OSError, json.JSONDecodeError):
        return default


def resp_command(parts: list[str]) -> bytes:
    encoded = [part.encode() for part in parts]
    return f"*{len(encoded)}\r\n".encode() + b"".join(
        f"${len(part)}\r\n".encode() + part + b"\r\n" for part in encoded
    )


def parse_resp(buffer: bytes, offset: int = 0) -> tuple[Any, int] | None:
    if offset >= len(buffer):
        return None
    prefix = buffer[offset : offset + 1]
    line_end = buffer.find(b"\r\n", offset + 1)
    if line_end < 0:
        return None
    header = buffer[offset + 1 : line_end]
    cursor = line_end + 2
    if prefix in {b"+", b"-"}:
        return header.decode(errors="replace"), cursor
    if prefix == b":":
        return int(header), cursor
    if prefix == b"$":
        size = int(header)
        if size < 0:
            return None, cursor
        if len(buffer) < cursor + size + 2:
            return None
        return buffer[cursor : cursor + size].decode(
            errors="replace"
        ), cursor + size + 2
    if prefix == b"*":
        count = int(header)
        values: list[Any] = []
        for _ in range(count):
            parsed = parse_resp(buffer, cursor)
            if parsed is None:
                return None
            value, cursor = parsed
            values.append(value)
        return values, cursor
    raise ValueError(f"unsupported RESP prefix {prefix!r}")


def redis_mget_json(keys: list[str]) -> tuple[dict[str, dict[str, Any]], str | None]:
    if not keys:
        return {}, None
    try:
        with socket.create_connection(("127.0.0.1", 6379), timeout=5) as conn:
            conn.sendall(resp_command(["MGET", *keys]))
            conn.settimeout(5)
            buffer = b""
            while True:
                parsed = parse_resp(buffer)
                if parsed is not None:
                    values, _ = parsed
                    break
                chunk = conn.recv(1024 * 1024)
                if not chunk:
                    return {}, "redis_connection_closed"
                buffer += chunk
    except (OSError, ValueError) as error:
        return {}, type(error).__name__
    if not isinstance(values, list) or len(values) != len(keys):
        return {}, "unexpected_redis_response"
    decoded: dict[str, dict[str, Any]] = {}
    for key, raw in zip(keys, values, strict=True):
        if not isinstance(raw, str):
            continue
        try:
            event = json.loads(raw)
        except json.JSONDecodeError:
            continue
        if isinstance(event, dict):
            decoded[key] = event
    return decoded, None


def redis_scan_keys(pattern: str) -> tuple[list[str], str | None]:
    keys: list[str] = []
    cursor = "0"
    try:
        with socket.create_connection(("127.0.0.1", 6379), timeout=5) as conn:
            conn.settimeout(5)
            while True:
                conn.sendall(
                    resp_command(["SCAN", cursor, "MATCH", pattern, "COUNT", "200"])
                )
                buffer = b""
                while True:
                    parsed = parse_resp(buffer)
                    if parsed is not None:
                        value, _ = parsed
                        break
                    chunk = conn.recv(1024 * 1024)
                    if not chunk:
                        return keys, "redis_connection_closed"
                    buffer += chunk
                if not isinstance(value, list) or len(value) != 2:
                    return keys, "unexpected_redis_response"
                cursor = str(value[0])
                if isinstance(value[1], list):
                    keys.extend(str(key) for key in value[1])
                if cursor == "0":
                    break
    except (OSError, ValueError) as error:
        return keys, type(error).__name__
    return keys, None


def redis_scan_json(pattern: str) -> tuple[dict[str, dict[str, Any]], str | None]:
    keys, error = redis_scan_keys(pattern)
    if error is not None:
        return {}, error
    if not keys:
        return {}, None
    return redis_mget_json(keys)


def subscribe(
    channels: list[str], duration_seconds: int, patterns: list[str] | None = None
):
    patterns = patterns or []
    if not channels and not patterns:
        return
    with socket.create_connection(("127.0.0.1", 6379), timeout=5) as conn:
        commands = b""
        if channels:
            commands += resp_command(["SUBSCRIBE", *channels])
        if patterns:
            commands += resp_command(["PSUBSCRIBE", *patterns])
        conn.sendall(commands)
        conn.setblocking(False)
        deadline = time.monotonic() + duration_seconds
        buffer = b""
        while time.monotonic() < deadline:
            ready, _, _ = select.select(
                [conn], [], [], min(1.0, deadline - time.monotonic())
            )
            if ready:
                chunk = conn.recv(1024 * 1024)
                if not chunk:
                    break
                buffer += chunk
            while buffer:
                parsed = parse_resp(buffer)
                if parsed is None:
                    break
                value, used = parsed
                buffer = buffer[used:]
                if isinstance(value, list) and len(value) == 3 and value[0] == "message":
                    yield str(value[1]), str(value[2])
                elif (
                    isinstance(value, list)
                    and len(value) == 4
                    and value[0] == "pmessage"
                ):
                    yield str(value[2]), str(value[3])


def retired_investor_timer(_args: argparse.Namespace) -> int:
    """Fail closed for stale host timer units that still invoke ``investor``."""

    print("LS investor U3 observer retired (LS BMT/UBT/NBT removed); no request sent")
    return 75


def fetch_json(url: str, timeout: int = 90) -> tuple[int, Any]:
    request = urllib.request.Request(url, headers={"Accept": "application/json"})
    try:
        with urllib.request.urlopen(request, timeout=timeout) as response:
            raw = response.read()
            return response.status, json.loads(raw)
    except urllib.error.HTTPError as error:
        raw = error.read()
        try:
            payload = json.loads(raw)
        except json.JSONDecodeError:
            payload = {"error": raw.decode(errors="replace")[:1000]}
        return error.code, payload


def response_error(payload: Any) -> str | None:
    """Preserve the bounded error text used by both direct and Gateway routes."""
    if not isinstance(payload, dict):
        return "non_object_response"
    for key in ("error", "message"):
        value = payload.get(key)
        if value is None:
            continue
        if isinstance(value, str):
            rendered = value.strip()
        else:
            rendered = json.dumps(
                value, ensure_ascii=False, sort_keys=True, default=str
            )
        if rendered:
            return rendered[:1000]
    return None


def account_identity_from_response(payload: Any) -> dict[str, Any] | None:
    if not isinstance(payload, dict):
        return None
    identity = payload.get("credential_identity")
    if not isinstance(identity, dict):
        details = payload.get("details")
        identity = (
            details.get("credential_identity") if isinstance(details, dict) else None
        )
    account = identity.get("account_identifier") if isinstance(identity, dict) else None
    return account if isinstance(account, dict) else None


def coordinator_credential_identity() -> tuple[dict[str, Any], str | None]:
    url = "http://127.0.0.1:2996/diagnostics/credential-identity"
    try:
        status, payload = fetch_json(url, timeout=5)
    except (OSError, TimeoutError, json.JSONDecodeError) as error:
        return {}, type(error).__name__
    if status != 200 or not isinstance(payload, dict):
        return {}, f"coordinator_identity_http_{status}"
    app_key = payload.get("app_key")
    if not isinstance(app_key, dict):
        return {}, "coordinator_identity_missing_app_key"
    return {"app_key": app_key}, None


def observe_nqes(args: argparse.Namespace) -> int:
    output = DIAGNOSTICS / "ls-nqes-live-verification.json"
    previous = read_json(output, {})
    if (
        previous.get("schema_version") == 2
        and previous.get("status") == "complete"
        and not args.force
    ):
        print("NQ/ES live verification already complete")
        return 0
    attempts = int(previous.get("attempts", 0))
    if attempts >= 5 and not args.force:
        print("NQ/ES live verification reached the bounded five-session attempt cap")
        return 75
    credential_identity, credential_identity_error = coordinator_credential_identity()
    account_identity: dict[str, Any] | None = None
    products: dict[str, Any] = {}
    for product in ("NQ", "ES"):
        url = f"http://127.0.0.1:2997/api/overseas-fo/quote/ls-proxy/{product}"
        try:
            status, payload = fetch_json(url)
        except (OSError, TimeoutError, json.JSONDecodeError) as error:
            status, payload = 0, {"error": type(error).__name__}
        account_identity = account_identity or account_identity_from_response(payload)
        products[product] = {
            "http_status": status,
            "product": payload.get("product") if isinstance(payload, dict) else None,
            "contract": payload.get("contract") if isinstance(payload, dict) else None,
            "master_tr": payload.get("master_tr")
            if isinstance(payload, dict)
            else None,
            "quote_tr": payload.get("quote_tr") if isinstance(payload, dict) else None,
            "orderbook_tr": payload.get("orderbook_tr")
            if isinstance(payload, dict)
            else None,
            "has_quote": bool(isinstance(payload, dict) and payload.get("quote")),
            "has_orderbook": bool(
                isinstance(payload, dict) and payload.get("orderbook")
            ),
            "o3101_diagnostic": payload.get("o3101_diagnostic")
            if isinstance(payload, dict)
            else None,
            "error": response_error(payload),
        }
    complete = all(
        item["http_status"] == 200
        and item["product"] == product
        and item["master_tr"] == "o3101"
        and item["quote_tr"] == "o3105"
        and item["orderbook_tr"] == "o3106"
        and item["has_quote"]
        and item["has_orderbook"]
        for product, item in products.items()
    )
    result = {
        "schema_version": 2,
        "gate": "EXT-LSNQES-1",
        "observed_at": datetime.now(UTC).isoformat(),
        "attempts": attempts + 1,
        "bounded_attempt_cap": 5,
        "internal_diagnostic_requests": 1,
        "broker_proxy_requests": 2,
        "credential_identity": {
            **credential_identity,
            "account_identifier": account_identity,
            "diagnostic_error": credential_identity_error,
        },
        "gubun_validation": {
            "sent_value": "",
            "spec_meaning": "입력구분(예비)",
            "spec_enumerated_values": [],
            "decision": "preserve_reserved_empty_value_and_validate_scheduled_response_summary",
        },
        "products": products,
        "status": "complete" if complete else "retry_next_valid_session",
    }
    atomic_json(output, result)
    print(json.dumps(result, ensure_ascii=False))
    return 0 if complete else 75


def retired_nqes_timer(_args: argparse.Namespace) -> int:
    """Fail closed for stale host timer units that still invoke ``nqes``."""

    print("NQ/ES scheduled live gate retired; no broker or diagnostic request sent")
    return 75


BROKER_MARKET_TO_REDIS = {
    "NAS": "us-nasdaq",
    "NYS": "us-nyse",
    "AMS": "us-amex",
}


def manifest_rows(payload: Any) -> dict[str, dict[str, Any]]:
    rows = payload.get("symbols", []) if isinstance(payload, dict) else payload
    if not isinstance(rows, list):
        return {}
    indexed: dict[str, dict[str, Any]] = {}
    for row in rows:
        if not isinstance(row, dict):
            continue
        symbol = str(row.get("symbol") or row.get("shcode") or "").strip().upper()
        if symbol:
            indexed[symbol] = row
    return indexed


def nasdaq_manifest_index(
    main_manifest: Any, shadow_manifest: Any
) -> dict[str, dict[str, Any]]:
    """Index symbols whose official listing and broker routing agree.

    Only symbols inside both manifests, with a non-empty official
    ``listing_exchange`` and matching ``main.exchange``/``main.exchcd`` route,
    are eligible. The official listing exchange is kept separate from the
    Redis ``market`` the broker route is expected to publish.
    """

    main_rows = manifest_rows(main_manifest)
    shadow_rows = manifest_rows(shadow_manifest)
    index: dict[str, dict[str, Any]] = {}
    for symbol in sorted(main_rows.keys() & shadow_rows.keys()):
        main = main_rows[symbol]
        shadow = shadow_rows[symbol]
        listing_exchange = (
            str(shadow.get("listing_exchange", "")).strip().upper()
        )
        broker_market = str(shadow.get("broker_market", "")).strip().upper()
        ls_exchcd = str(shadow.get("ls_exchcd", "")).strip()
        expected_market = BROKER_MARKET_TO_REDIS.get(broker_market)
        if not listing_exchange or expected_market is None:
            continue
        if str(main.get("exchange", "")).strip().upper() != broker_market:
            continue
        if str(main.get("exchcd", "")).strip() != ls_exchcd:
            continue
        index[symbol] = {
            "listing_exchange": listing_exchange,
            "broker_market": broker_market,
            "ls_exchcd": ls_exchcd,
            "expected_redis_market": expected_market,
        }
    return index


def validated_previous_captures(
    previous: Any, index: dict[str, dict[str, Any]]
) -> dict[str, dict[str, Any]]:
    """Reuse prior captures only when they still pass the listing index."""

    if not isinstance(previous, dict) or previous.get("schema_version") not in (2, 3):
        return {}
    raw = previous.get("captured")
    if not isinstance(raw, dict):
        return {}
    captures: dict[str, dict[str, Any]] = {}
    for raw_symbol, capture in raw.items():
        symbol = str(raw_symbol).strip().upper()
        routing = index.get(symbol)
        if routing is None or not isinstance(capture, dict):
            continue
        if capture.get("market") != routing["expected_redis_market"]:
            continue
        captures[symbol] = {
            "observed_at": capture.get("observed_at"),
            "listing_exchange": routing["listing_exchange"],
            "broker_market": routing["broker_market"],
            "ls_exchcd": routing["ls_exchcd"],
            "market": routing["expected_redis_market"],
            "price": capture.get("price"),
            "session_code": capture.get("session_code"),
        }
    return captures


def nasdaq_listing_coverage(
    required: list[str],
    index: dict[str, dict[str, Any]],
    captured: dict[str, Any],
) -> tuple[str, list[str], list[str]]:
    """Require at least one route-validated capture per official listing exchange.

    A capture only counts when its symbol is in the listing index and its Redis
    ``market`` matches the broker route. An explicit reject never satisfies a
    listing exchange.
    """

    satisfied: set[str] = set()
    for symbol, capture in captured.items():
        routing = index.get(symbol)
        if routing is None or not isinstance(capture, dict):
            continue
        if capture.get("market") != routing["expected_redis_market"]:
            continue
        listing_exchange = routing["listing_exchange"]
        if listing_exchange in required:
            satisfied.add(listing_exchange)
    satisfied_list = [exchange for exchange in required if exchange in satisfied]
    pending = [exchange for exchange in required if exchange not in satisfied]
    status = "complete" if required and not pending else "retry_next_us_session"
    return status, satisfied_list, pending


def subscription_event_for_symbol(
    event: Any, expected: set[str], trade_tr: str, kinds: set[str]
) -> tuple[str, dict[str, Any]] | None:
    if not isinstance(event, dict):
        return None
    symbol = str(event.get("symbol", "")).strip().upper()
    if (
        symbol not in expected
        or event.get("tr_cd") != trade_tr
        or event.get("kind") not in kinds
    ):
        return None
    if not str(event.get("response_code", "")).strip():
        return None
    return symbol, event


def explicit_reject(event: Any, reject_kind: str) -> bool:
    response_code = (
        str(event.get("response_code", "")).strip() if isinstance(event, dict) else ""
    )
    return bool(
        isinstance(event, dict)
        and event.get("kind") == reject_kind
        and response_code
        and response_code != "00000"
    )


def observe_nasdaq(args: argparse.Namespace) -> int:
    output = DIAGNOSTICS / "nasdaq-ls-live-tick-verification.json"
    previous = read_json(output, {})
    contract = read_json(MARKET_EVENT_CONTRACT, {})
    observer_contract = (
        contract.get("nasdaq_observer") if isinstance(contract, dict) else None
    )
    events = contract.get("events") if isinstance(contract, dict) else None
    if not isinstance(observer_contract, dict) or not isinstance(events, dict):
        print("checked-in LS market event contract is unavailable")
        return 75
    required = [
        str(exchange).strip().upper()
        for exchange in observer_contract.get("required_listing_exchanges", [])
    ]
    if (
        previous.get("schema_version") == 3
        and previous.get("contract_version") == contract.get("version")
        and previous.get("required_listing_exchanges") == required
        and previous.get("status") == "complete"
        and not args.force
    ):
        print("Nasdaq shadow live-tick verification already complete")
        return 0
    main_path = ROOT / observer_contract["main_manifest"]
    shadow_path = ROOT / observer_contract["shadow_manifest"]
    main_manifest = read_json(main_path, [])
    shadow_manifest = read_json(shadow_path, {})
    index = nasdaq_manifest_index(main_manifest, shadow_manifest)
    indexed_symbols = set(index)
    trade_tr = str(observer_contract["trade_tr"])
    trade_kind = str(events["trade"]["kind"])
    symbol_field = str(events["trade"]["symbol_field"])
    ack_kind = str(events["subscription_ack"]["kind"])
    reject_kind = str(events["subscription_reject"]["kind"])
    status_kinds = {ack_kind, reject_kind}

    captured = validated_previous_captures(previous, index)
    status_key_pattern = str(contract["redis"]["subscription_status_key_pattern"])
    persisted, redis_status_error = redis_scan_json(
        status_key_pattern.format(tr_cd=trade_tr, symbol="*")
    )
    subscriptions: dict[str, dict[str, Any]] = {}
    for symbol in index:
        key = status_key_pattern.format(tr_cd=trade_tr, symbol=symbol)
        parsed = subscription_event_for_symbol(
            persisted.get(key), indexed_symbols, trade_tr, status_kinds
        )
        if parsed is not None:
            subscriptions[parsed[0]] = parsed[1]

    status, satisfied, pending = nasdaq_listing_coverage(required, index, captured)
    trade_pattern = str(contract["redis"]["trade_channel_pattern"]).format(symbol="*")
    status_channel = str(contract["redis"]["subscription_status_channel"])
    if index and pending:
        for channel, payload in subscribe(
            [status_channel], args.duration, patterns=[trade_pattern]
        ):
            try:
                event = json.loads(payload)
            except json.JSONDecodeError:
                continue
            if channel == status_channel:
                parsed = subscription_event_for_symbol(
                    event, indexed_symbols, trade_tr, status_kinds
                )
                if parsed is not None:
                    subscriptions[parsed[0]] = parsed[1]
                continue
            if not isinstance(event, dict):
                continue
            symbol = str(event.get(symbol_field, "")).strip().upper()
            routing = index.get(symbol)
            if (
                event.get("kind") != trade_kind
                or routing is None
                or event.get("market") != routing["expected_redis_market"]
            ):
                continue
            captured[symbol] = {
                "observed_at": datetime.now(UTC).isoformat(),
                "listing_exchange": routing["listing_exchange"],
                "broker_market": routing["broker_market"],
                "ls_exchcd": routing["ls_exchcd"],
                "market": routing["expected_redis_market"],
                "price": event.get("price"),
                "session_code": event.get("session_code"),
            }
            status, satisfied, pending = nasdaq_listing_coverage(
                required, index, captured
            )
            if not pending:
                break

    acknowledged = sorted(
        symbol
        for symbol, event in subscriptions.items()
        if event.get("kind") == ack_kind
    )
    rejected = sorted(
        symbol
        for symbol, event in subscriptions.items()
        if explicit_reject(event, reject_kind)
    )
    captured_symbols = sorted(captured)
    status, satisfied, pending = nasdaq_listing_coverage(required, index, captured)
    complete = status == "complete"
    result = {
        "schema_version": 3,
        "gate": "EXT-NASDAQ-1/live_tick_shadow",
        "contract_version": contract.get("version"),
        "observed_at": datetime.now(UTC).isoformat(),
        "extra_ls_subscriptions": 0,
        "external_requests": 0,
        "required_listing_exchanges": required,
        "satisfied_listing_exchanges": satisfied,
        "pending_listing_exchanges": pending,
        "manifest_intersection_count": len(index),
        "acknowledged_symbols": acknowledged,
        "rejected_symbols": rejected,
        "captured_symbols": captured_symbols,
        "subscription_status_read_error": redis_status_error,
        "captured": captured,
        "status": status,
    }
    atomic_json(output, result)
    print(
        json.dumps(
            {
                "status": status,
                "required_listing_exchanges": required,
                "satisfied_listing_exchanges": satisfied,
                "pending_listing_exchanges": pending,
                "acknowledged_symbols": acknowledged,
                "rejected_symbols": rejected,
                "captured_symbols": captured_symbols,
            },
            ensure_ascii=False,
        )
    )
    return 0 if complete else 75


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument(
        "mode", choices=("investor", "nqes", "nqes-diagnostic", "nasdaq")
    )
    parser.add_argument("--duration", type=int, default=900)
    parser.add_argument("--force", action="store_true")
    args = parser.parse_args()
    if not 1 <= args.duration <= 1800:
        parser.error("--duration must be between 1 and 1800 seconds")
    return {
        "investor": retired_investor_timer,
        "nqes": retired_nqes_timer,
        "nqes-diagnostic": observe_nqes,
        "nasdaq": observe_nasdaq,
    }[args.mode](args)


if __name__ == "__main__":
    raise SystemExit(main())
