#!/usr/bin/env python3
"""Judge the N14 batch matrix for substitute or captured requests; never activate policy.

The repository fixture substitute describes request shape, not observed traffic.
The measurement producer must supply one measured JSON point per matrix cell.
Missing evidence is unavailable, never a passing measurement.
"""
import argparse
import hashlib
import json
import math
from pathlib import Path
from urllib.parse import urlparse

from n14_r13_replay import load_capture


SIZES = (50, 100, 200)
PHASES = ("cold", "warm")
JOBS = (1, 2)
SOURCE_PATHS = (
    "apps/open-trading-api/core-engine-rust/src/watch_bot/cycle/metrics_fixture.rs",
    "apps/open-trading-api/core-engine-rust/src/watch_bot/tests.rs",
    "tests/e2e/specs/watch-bot.mobile.spec.ts",
    "tests/e2e/specs/watch-bot.desktop.spec.ts",
    "apps/open-trading-api/core-engine-rust/src/series_fetch.rs",
)
OPERATING_SCALE = {
    "observed_at": "2026-09-24 19:5x Asia/Seoul",
    "reported_by": "coordinator read-only operational status",
    "feed_demand_symbols": 31,
    "feed_domestic_symbols": 6,
    "ls_session_1_trade_slots": 31,
    "quote_subscription_symbols": 31,
}
LIMITS = {
    "samples_min": 20,
    "completion_rate_min": 0.99,
    "cycle_p95_ms_max": 15000,
    "chunk_p95_ms_max": 5000,
    "rss_ratio_max": 1.25,
    "redis_connections_increase_max": 0,
    "feed_session_reserve_violations_max": 0,
    "same_coordinate_retries_ge_3_max": 0,
}


def isolated_redis(value):
    if not value:
        return False
    parsed = urlparse(value)
    return (parsed.scheme in ("redis", "rediss")
            and parsed.hostname in ("127.0.0.1", "localhost", "::1")
            and parsed.port == 6416 and parsed.path == "/14")


def build_substitute(root):
    source_record = []
    contents = {}
    for relative in SOURCE_PATHS:
        raw = (root / relative).read_bytes()
        contents[relative] = raw.decode()
        source_record.append({"path": relative, "sha256": hashlib.sha256(raw).hexdigest()})
    fixture = contents[SOURCE_PATHS[0]]
    rust_tests = contents[SOURCE_PATHS[1]]
    mobile = contents[SOURCE_PATHS[2]]
    desktop = contents[SOURCE_PATHS[3]]
    fetch = contents[SOURCE_PATHS[4]]
    for value, body in (
        ('"market_session":"J"', fixture), ('"signal_timeframe":"1m"', fixture),
        ('"interval_seconds":30', fixture), ('0..120', fixture),
        ('signal_timeframe: "daily"', rust_tests), ('signal_timeframe: "15m"', rust_tests),
        ('signal_timeframe: "D"', mobile), ('signal_timeframe: "D"', desktop),
        ('max_bars: policy.max_bars', fetch), ('codes.chunks(policy.max_codes)', fetch),
    ):
        if value not in body:
            raise ValueError(f"fixture shape changed: {value}")
    # The fixture has synthetic 6-digit KR codes. Preserve their format and
    # duplicate the 31-symbol scale; these are not operational symbol identities.
    cycles = []
    for size in SIZES:
        codes = [f"{index + 1:06d}" for index in range(size)]
        for sample in range(LIMITS["samples_min"]):
            cycles.append({"symbols": size, "sample": sample + 1,
                           "codes": codes, "market_session": "J", "timeframe": "1m",
                           "max_bars": 1560, "batch_size": 200,
                           "fixture_history_bars": 120})
    return {"schema_version": 1, "source_kind": "replay_substitute_no_operational_capture",
            "source_record": source_record, "operating_scale": OPERATING_SCALE,
            "request_shape": {"batch_fixture": "J/1m/30s/120 local history bars",
                              "other_job_timeframes": ["daily", "15m", "D"],
                              "batch_max_bars": 1560, "batch_max_codes": 200},
            "limitations": ["No operational watch-bot request replay exists in the repository",
                            "Symbol identities and session/timeframe mix are not observed",
                            "Repeated symbols are synthetic scaling, not an E0 capacity sample"],
            "cycles": cycles}


def source_identity(path, root):
    if path is None:
        return None, "replay_substitute_workload_missing"
    try:
        resolved = path.resolve(strict=True)
        resolved.relative_to(root.resolve())
        raw = resolved.read_bytes()
        trace = json.loads(raw)
        if trace.get("source_kind") != "replay_substitute_no_operational_capture" or not trace.get("source_record"):
            return None, "replay_substitute_provenance_missing"
        if trace != build_substitute(root):
            return None, "replay_substitute_source_or_shape_mismatch"
        cycles = trace.get("cycles")
        if not isinstance(cycles, list) or not cycles:
            return None, "replay_substitute_cycles_missing"
        by_size = {size: 0 for size in SIZES}
        for cycle in cycles:
            if not isinstance(cycle.get("codes"), list) or not cycle.get("market_session") or not cycle.get("max_bars"):
                return None, "replay_substitute_cycle_shape_invalid"
            size = cycle.get("symbols")
            if size not in by_size or len(cycle["codes"]) != size or len(set(cycle["codes"])) != size:
                return None, "replay_substitute_symbol_count_invalid"
            by_size[size] += 1
        if any(count < LIMITS["samples_min"] for count in by_size.values()):
            return None, "replay_substitute_samples_below_20"
        return {"path": str(resolved), "sha256": hashlib.sha256(raw).hexdigest(),
                "source_record": trace["source_record"], "cycles": len(cycles),
                "cycles_by_size": by_size, "source_kind": trace["source_kind"],
                "operating_scale": trace["operating_scale"],
                "limitations": trace["limitations"]}, None
    except (OSError, ValueError, TypeError, json.JSONDecodeError):
        return None, "replay_substitute_unreadable"


def evaluate(point):
    missing = [key for key in (
        "samples", "completed_within_cycle_budget", "cycle_p95_ms", "chunk_p95_ms",
        "gateway_rss_peak_bytes", "get_baseline_rss_peak_bytes",
        "redis_connections_increase", "feed_session_reserve_violations",
        "same_coordinate_retries_ge_3") if key not in point]
    if missing:
        return "unavailable", ["missing_measurement:" + key for key in missing]
    for key in ("samples", "completed_within_cycle_budget", "cycle_p95_ms", "chunk_p95_ms",
                "gateway_rss_peak_bytes", "get_baseline_rss_peak_bytes", "redis_connections_increase",
                "feed_session_reserve_violations", "same_coordinate_retries_ge_3"):
        value = point[key]
        if not isinstance(value, (int, float)) or not math.isfinite(value) or value < 0:
            return "unavailable", ["invalid_measurement:" + key]
    samples = point["samples"]
    baseline = point["get_baseline_rss_peak_bytes"]
    completed = point["completed_within_cycle_budget"]
    if (not isinstance(samples, int) or isinstance(samples, bool) or samples <= 0
            or not isinstance(completed, int) or isinstance(completed, bool)
            or completed > samples or not isinstance(baseline, (int, float)) or baseline <= 0):
        return "unavailable", ["invalid_sample_or_get_baseline"]
    completion_rate = point["completed_within_cycle_budget"] / samples
    failed = []
    if samples < LIMITS["samples_min"]:
        failed.append("samples_min")
    if completion_rate < LIMITS["completion_rate_min"]:
        failed.append("completion_rate_min")
    if point["cycle_p95_ms"] > LIMITS["cycle_p95_ms_max"]:
        failed.append("cycle_p95_ms_max")
    if point["chunk_p95_ms"] > LIMITS["chunk_p95_ms_max"]:
        failed.append("chunk_p95_ms_max")
    if point["gateway_rss_peak_bytes"] / baseline > LIMITS["rss_ratio_max"]:
        failed.append("rss_ratio_max")
    for key in ("redis_connections_increase", "feed_session_reserve_violations", "same_coordinate_retries_ge_3"):
        if point[key] > LIMITS[key + "_max"]:
            failed.append(key + "_max")
    return ("fail" if failed else "pass"), failed


def run(args):
    root = Path(__file__).resolve().parent.parent
    policy_path = root / "apps/open-trading-api/contracts/candle-batch-policy-candidate-n14-e0.json"
    policy_raw = policy_path.read_bytes()
    policy = json.loads(policy_raw)
    if (policy.get("revision") != "n14-e0-w-e-b1" or policy.get("max_codes") != 200
            or policy.get("max_bars") != 1560 or policy.get("timeout_ms") != 5000):
        raise ValueError("candidate policy differs from fixed E0 gate input")
    policy_sha256 = hashlib.sha256(policy_raw).hexdigest()
    if args.workload_replay:
        try:
            replay = load_capture(args.workload_replay)
            source = {key: value for key, value in replay.items() if key != "cycles"}
            source_error = None
        except (OSError, ValueError) as exc:
            source, source_error = None, f"operational_capture_invalid:{exc}"
    else:
        source, source_error = source_identity(args.workload, root)
    redis_error = None if isolated_redis(args.redis_url) else "isolated_redis_db14_unavailable"
    points = {}
    if args.measurements and args.measurements.is_file():
        data = json.loads(args.measurements.read_text())
        if source and data.get("workload_sha256") != source["sha256"]:
            source_error = "measurement_workload_hash_mismatch"
        if data.get("policy_sha256") != policy_sha256:
            source_error = "measurement_policy_hash_mismatch"
        for point in data.get("cells", []):
            key = (point.get("symbols"), point.get("phase"), point.get("jobs"))
            if key in points:
                raise ValueError(f"duplicate cell {key}")
            points[key] = point
    cells = []
    for symbols in SIZES:
        for phase in PHASES:
            for jobs in JOBS:
                point = points.get((symbols, phase, jobs))
                reasons = [reason for reason in (source_error, redis_error) if reason]
                if not point:
                    reasons.append("measurement_missing")
                if reasons:
                    status = "unavailable"
                else:
                    status, reasons = evaluate(point)
                completion_rate = None
                rss_increase_pct = None
                if point and isinstance(point.get("samples"), int) and point["samples"] > 0:
                    completed = point.get("completed_within_cycle_budget")
                    if isinstance(completed, int):
                        completion_rate = completed / point["samples"]
                if point and isinstance(point.get("get_baseline_rss_peak_bytes"), (int, float)):
                    baseline = point["get_baseline_rss_peak_bytes"]
                    peak = point.get("gateway_rss_peak_bytes")
                    if baseline > 0 and isinstance(peak, (int, float)):
                        rss_increase_pct = (peak / baseline - 1) * 100
                cells.append({"symbols": symbols, "phase": phase, "jobs": jobs,
                              "status": status, "reasons": reasons,
                              "completion_rate": completion_rate,
                              "rss_increase_pct": rss_increase_pct,
                              "measurement": point})
    return {"schema_version": 1, "workload": source,
            "policy": {"path": str(policy_path), "sha256": policy_sha256,
                       "revision": policy["revision"]}, "limits": LIMITS,
            "measurements_path": str(args.measurements) if args.measurements else None,
            "cells": cells,
            "verdict": "pass" if all(c["status"] == "pass" for c in cells) else
                       "fail" if any(c["status"] == "fail" for c in cells) else "unavailable",
            "activation": "unchanged_unset"}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--build-substitute", type=Path, help="write fixture-derived substitute trace")
    parser.add_argument("--workload", type=Path, help="fixture-derived substitute trace")
    parser.add_argument("--workload-replay", type=Path, help="gateway operational capture JSONL")
    parser.add_argument("--redis-url", help="isolated loopback Redis port 6416 DB 14 URL")
    parser.add_argument("--measurements", type=Path, help="JSON measurements from the replay producer")
    parser.add_argument("--output", required=True, type=Path)
    args = parser.parse_args()
    if args.workload and args.workload_replay:
        parser.error("--workload and --workload-replay are mutually exclusive")
    if args.build_substitute:
        args.build_substitute.parent.mkdir(parents=True, exist_ok=True)
        args.build_substitute.write_text(json.dumps(
            build_substitute(Path(__file__).resolve().parent.parent), ensure_ascii=False,
            indent=2) + "\n")
        if not args.workload:
            args.workload = args.build_substitute
    result = run(args)
    args.output.parent.mkdir(parents=True, exist_ok=True)
    args.output.write_text(json.dumps(result, ensure_ascii=False, indent=2) + "\n")
    print(json.dumps({"verdict": result["verdict"], "cells": len(result["cells"]),
                      "pass": sum(c["status"] == "pass" for c in result["cells"]),
                      "fail": sum(c["status"] == "fail" for c in result["cells"]),
                      "unavailable": sum(c["status"] == "unavailable" for c in result["cells"])}))


if __name__ == "__main__":
    main()
