"""Strict loader for the opt-in gateway candle request capture (schema 1)."""
import hashlib
import json
import re
from datetime import datetime
from pathlib import Path


CODE = re.compile(r"[A-Z0-9._-]{1,10}\Z")
HASH = re.compile(r"[0-9a-f]{64}\Z")
SIZES = (50, 100, 200)
MIN_SAMPLES = 20


def capture_bytes(path: Path):
    if path.is_dir():
        segments = [path / name for name in ("requests.jsonl.3", "requests.jsonl.2", "requests.jsonl.1", "requests.jsonl")]
        existing = [segment for segment in segments if segment.is_file()]
        if not existing:
            raise ValueError("capture directory has no JSONL segments")
        return b"".join(segment.read_bytes() for segment in existing)
    return path.read_bytes()


def load_capture(path: Path):
    raw = capture_bytes(path)
    rows = []
    get_requests = 0
    invalid_batch_requests = 0
    for line_number, line in enumerate(raw.splitlines(), 1):
        if not line.strip():
            continue
        try:
            row = json.loads(line)
        except json.JSONDecodeError as exc:
            raise ValueError(f"capture line {line_number}: invalid JSON") from exc
        if not isinstance(row, dict) or row.get("schema_version") != 1 or row.get("route") not in ("get", "batch"):
            raise ValueError(f"capture line {line_number}: unsupported schema or route")
        try:
            captured_at = datetime.fromisoformat(row["requested_at"].replace("Z", "+00:00"))
            if captured_at.tzinfo is None:
                raise ValueError("timezone missing")
        except (KeyError, AttributeError, ValueError) as exc:
            raise ValueError(f"capture line {line_number}: invalid request time") from exc
        if not isinstance(row.get("requester_key_hash"), str) or not HASH.fullmatch(row["requester_key_hash"]):
            raise ValueError(f"capture line {line_number}: invalid requester hash")
        if not isinstance(row.get("response_bytes"), int) or row["response_bytes"] < 0 or not isinstance(row.get("latency_ms"), (int, float)) or row["latency_ms"] < 0:
            raise ValueError(f"capture line {line_number}: invalid response measurement")
        if row["route"] == "get":
            get_requests += 1
            continue
        if row.get("status") not in (200, 503):
            continue
        codes = row.get("codes")
        range_value = row.get("range")
        if (not isinstance(codes, list) or not codes or len(codes) > 200 or
                any(not isinstance(code, str) or not CODE.fullmatch(code) or
                    (code.isdigit() and len(code) != 6) for code in codes) or
                len(set(codes)) != len(codes) or row.get("codes_truncated") is not False or
                row.get("code_count") != len(codes) or not isinstance(range_value, dict) or
                range_value.get("timeframe") != "1m" or
                not isinstance(range_value.get("max_bars"), int) or range_value["max_bars"] < 1 or range_value["max_bars"] > 1560 or
                not isinstance(range_value.get("trading_date"), str) or not re.fullmatch(r"\d{4}-\d{2}-\d{2}", range_value["trading_date"]) or
                not isinstance(range_value.get("as_of"), str) or
                row.get("market_session") not in ("j", "nx", "un", "regular", "nxt_pre", "nxt_after", "krx_post_offhours", "daytime", "premarket", "after") or
                row.get("venue") not in ("krx", "nxt", "unified", "us")):
            invalid_batch_requests += 1
            continue
        try:
            as_of = datetime.fromisoformat(range_value["as_of"].replace("Z", "+00:00"))
            date = datetime.fromisoformat(range_value["trading_date"])
            if as_of.tzinfo is None or date.date().isoformat() != range_value["trading_date"]:
                raise ValueError("invalid date or timezone")
        except ValueError as exc:
            raise ValueError(f"capture line {line_number}: invalid replay date") from exc
        rows.append(row)
    if len(rows) < MIN_SAMPLES:
        raise ValueError(f"capture has {len(rows)} eligible batch requests; need {MIN_SAMPLES}")
    cycles = []
    for size in SIZES:
        for sample, row in enumerate(rows):
            codes = row["codes"][:size]
            used = set(codes)
            synthetic = 0
            while len(codes) < size:
                candidate = f"9{synthetic:05d}"
                synthetic += 1
                if candidate not in used:
                    codes.append(candidate)
                    used.add(candidate)
            cycles.append({"symbols": size, "sample": sample + 1, "codes": codes,
                           "original_code_count": len(row["codes"]),
                           "scaled_symbols": size != len(row["codes"]),
                           "market_session": row["market_session"], "venue": row["venue"],
                           "trading_date": row["range"]["trading_date"],
                           "as_of": row["range"]["as_of"],
                           "captured_at": row["requested_at"],
                           "observed_response_bytes": row["response_bytes"],
                           "observed_latency_ms": row["latency_ms"],
                           "timeframe": "1m", "max_bars": row["range"]["max_bars"]})
    return {"source_kind": "operational_capture_scaled_matrix", "path": str(path.resolve()),
            "sha256": hashlib.sha256(raw).hexdigest(), "eligible_batch_requests": len(rows),
            "get_requests": get_requests,
            "invalid_batch_requests": invalid_batch_requests,
            "selected_samples_per_cell": MIN_SAMPLES,
            "cycles_by_size": {size: len(rows) for size in SIZES},
            "scaled_symbols": any(cycle["scaled_symbols"] for cycle in cycles),
            "limitations": ["Symbol counts are scaled to the fixed 50/100/200 matrix; response bars come from isolated fixture Redis."],
            "cycles": cycles}
