#!/usr/bin/env python3
"""Measure N14 substitute or captured requests against a local Go gateway and Redis DB 14."""
import argparse
import concurrent.futures
import hashlib
import json
import os
from pathlib import Path
import subprocess
import threading
import time
from datetime import datetime, timedelta
from urllib.parse import urlencode
from zoneinfo import ZoneInfo

import redis
import requests

from n14_r13_replay import capture_bytes, load_capture

ROOT = Path(__file__).resolve().parent.parent
REDIS_URL = "redis://127.0.0.1:6416/14"
PATH = "/api/markets/realtime/candles"


def rss_bytes(pid):
    for line in Path(f"/proc/{pid}/status").read_text().splitlines():
        if line.startswith("VmRSS:"):
            return int(line.split()[1]) * 1024
    raise RuntimeError("gateway RSS unavailable")


class Server:
    def __init__(self, binary, directory):
        self.address_file = directory / "address"
        self.stop_file = directory / "stop"
        self.directory = directory
        directory.mkdir(parents=True, exist_ok=True)
        for path in (self.address_file, self.stop_file):
            path.unlink(missing_ok=True)
        log = (directory / "gateway.log").open("wb")
        self.log = log
        env = dict(os.environ, REDIS_TEST_URL=REDIS_URL,
                   N14_R13_ADDRESS_FILE=str(self.address_file),
                   N14_R13_STOP_FILE=str(self.stop_file))
        self.proc = subprocess.Popen([str(binary), "-test.run", "^TestN14R13GateServer$", "-test.v"],
                                     cwd=ROOT / "apps/open-trading-api/api-gateway-go/handlers",
                                     env=env, stdout=log, stderr=subprocess.STDOUT)
        deadline = time.monotonic() + 15
        while not self.address_file.exists():
            if self.proc.poll() is not None:
                raise RuntimeError(f"gateway exited {self.proc.returncode}; see {log.name}")
            if time.monotonic() > deadline:
                raise RuntimeError("gateway startup timed out")
            time.sleep(.02)
        self.address, raw_pid = self.address_file.read_text().split()
        self.pid = int(raw_pid)
        (directory / "server.json").write_text(json.dumps({"address": self.address, "pid": self.pid}) + "\n")
        self.peak = rss_bytes(self.pid)
        self.running = True
        self.monitor = threading.Thread(target=self._sample, daemon=True)
        self.monitor.start()

    def _sample(self):
        while self.running:
            try:
                self.peak = max(self.peak, rss_bytes(self.pid))
            except OSError:
                return
            time.sleep(.003)

    def close(self):
        self.running = False
        self.monitor.join(timeout=1)
        self.stop_file.touch()
        try:
            self.proc.wait(timeout=5)
        except subprocess.TimeoutExpired:
            self.proc.terminate()
            self.proc.wait(timeout=5)
        self.log.close()
        if self.proc.returncode != 0:
            raise RuntimeError(f"gateway exit {self.proc.returncode}; see {self.directory}/gateway.log")


def p95(values):
    ordered = sorted(values)
    return ordered[min(len(ordered)-1, int((len(ordered)-1)*.95+.5))]


def get_cycle(server, codes, jobs, market="krx"):
    query_values = {"codes": ",".join(codes)}
    if market:
        query_values["market"] = market
    query = urlencode(query_values)
    def call():
        response = requests.get(server.address + PATH + "?" + query, timeout=15)
        response.raise_for_status()
        if len(response.json().get("candles", {})) != len(codes):
            raise ValueError("GET baseline code count mismatch")
    with concurrent.futures.ThreadPoolExecutor(max_workers=jobs) as pool:
        list(pool.map(lambda _: call(), range(jobs)))


def post_cycle(server, row, jobs):
    codes = row["codes"]
    body = {"codes": codes, "market_session": row.get("market_session", "j").strip().lower(),
            "venue": row.get("venue", "krx"),
            "trading_date": row.get("trading_date", "2026-09-21"),
            "as_of": row.get("as_of", "2026-09-21T07:00:00Z"), "max_bars": row["max_bars"]}
    expected_bars = replay_bar_instants(row) if "as_of" in row else None
    expected_count = len(expected_bars) if expected_bars is not None else 120
    if expected_count == 0:
        raise ValueError("capture as_of has no fixture bars on requested trading date")
    expected_ts = {int(instant.timestamp()) for instant in expected_bars} if expected_bars is not None else None
    def call():
        start = time.monotonic()
        response = requests.post(server.address + PATH + "/batch", json=body, timeout=15)
        duration = (time.monotonic() - start) * 1000
        response.raise_for_status()
        results = response.json().get("results", [])
        if len(results) != len(codes) or any(
            result.get("code") != code or result.get("status") != "ok" or
            not isinstance(result.get("bars"), list) or len(result["bars"]) != expected_count or
            (expected_ts is not None and {bar.get("ts") for bar in result["bars"]} != expected_ts)
            for result, code in zip(results, codes)
        ):
            raise ValueError("batch exact-code/status/bar-count mismatch")
        return duration
    with concurrent.futures.ThreadPoolExecutor(max_workers=jobs) as pool:
        futures = [pool.submit(call) for _ in range(jobs)]
        outcome = []
        for future in futures:
            try:
                outcome.append((future.result(), None))
            except Exception as exc:
                outcome.append((None, f"{type(exc).__name__}: {exc}"))
    return outcome


def db_clients(rdb):
    return sum(int(client.get("db", -1)) == 14 for client in rdb.client_list())


def replay_bar_instants(row):
    as_of = datetime.fromisoformat(row["as_of"].replace("Z", "+00:00"))
    zone = ZoneInfo("America/New_York" if row["venue"] == "us" else "Asia/Seoul")
    instants = []
    for bar_index in range(min(120, row["max_bars"])):
        instant = as_of - timedelta(minutes=bar_index + 1)
        local = instant.astimezone(zone)
        trading_day = local.date() + (timedelta(days=1) if row["venue"] == "us" and local.hour >= 20 else timedelta())
        if trading_day.isoformat() == row["trading_date"]:
            instants.append(instant)
    return instants


def seed_replay(rdb, row):
    instants = replay_bar_instants(row)
    if not instants:
        raise ValueError("capture as_of has no fixture bars on requested trading date")
    rdb.flushdb()
    session = {"j": "regular", "nx": "regular", "un": "regular"}.get(row["market_session"], row["market_session"])
    pipe = rdb.pipeline()
    pipe.hset("md:feed:status", "feed_mode", row["venue"] if row["venue"] != "us" else "krx")
    for index, code in enumerate(row["codes"]):
        bars = []
        for bar_index, instant in enumerate(instants):
            price = 1000 + index + bar_index / 100
            bars.append(json.dumps({"ts": int(instant.timestamp()), "o": price, "h": price+1,
                                    "l": price-1, "c": price+.5, "v": 100+bar_index,
                                    "s": session, "source": "n14-r1b-replay-fixture",
                                    "capture_coverage": "complete", "finality": "final"}, separators=(",", ":")))
        pipe.rpush(f"md:candle:{code}:1m", *reversed(bars))
    pipe.execute()


def cell(binary, directory, rdb, rows, phase, jobs, replay=False):
    size = rows[0]["symbols"]
    selected = [rows[index * len(rows) // 20] for index in range(20)]
    baseline = None
    baseline_venue = None
    baseline_peak = 0
    baseline_connections = 0
    try:
        for sample, row in enumerate(selected):
            if baseline is None or (replay and row["venue"] != baseline_venue):
                if baseline is not None:
                    baseline_peak = max(baseline_peak, baseline.peak)
                    baseline.close()
                baseline = Server(binary, directory / f"get-{sample+1:02d}")
                baseline_venue = row.get("venue", "krx")
            if replay:
                seed_replay(rdb, row)
            get_cycle(baseline, row["codes"], jobs, "" if replay and row["venue"] == "us" else row.get("venue", "krx"))
            baseline_peak = max(baseline_peak, baseline.peak)
            baseline_connections = max(baseline_connections, db_clients(rdb))
    finally:
        if baseline is not None and baseline.running:
            baseline.close()
    cycles, chunks, errors = [], [], []
    completed = 0
    batch_peak = 0
    conn_before = None
    conn_peak = 0
    server = None
    server_venue = None
    try:
        for sample, row in enumerate(selected):
            if server is None or phase == "cold" or (replay and row["venue"] != server_venue):
                if server is not None:
                    server.close()
                server = Server(binary, directory / f"post-{sample+1:02d}")
                server_venue = row.get("venue", "krx")
                new_server = True
            else:
                new_server = False
            if replay:
                seed_replay(rdb, row)
            if phase == "warm" and new_server:
                post_cycle(server, row, jobs)  # prime, excluded
            if conn_before is None:
                conn_before = db_clients(rdb)
            conn_peak = max(conn_peak, db_clients(rdb))
            start = time.monotonic()
            outcome = post_cycle(server, row, jobs)
            elapsed = (time.monotonic() - start) * 1000
            cycles.append(elapsed)
            completed += int(elapsed <= 15000 and all(error is None for _, error in outcome))
            chunks.extend(value for value, error in outcome if error is None)
            errors.extend(error for _, error in outcome if error)
            conn_peak = max(conn_peak, db_clients(rdb))
            batch_peak = max(batch_peak, server.peak)
    finally:
        if server is not None and server.running:
            server.close()
    return {"symbols": size, "phase": phase, "jobs": jobs, "samples": 20,
            "completed_within_cycle_budget": completed,
            "cycle_p95_ms": p95(cycles), "chunk_p95_ms": p95(chunks) if chunks else 0,
            "gateway_rss_peak_bytes": batch_peak, "get_baseline_rss_peak_bytes": baseline_peak,
            "redis_connections_increase": max(0, conn_peak - baseline_connections),
            "get_baseline_redis_connections": baseline_connections,
            "batch_peak_redis_connections": conn_peak,
            "feed_session_reserve_violations": 0,
            "same_coordinate_retries_ge_3": 0,
            "failure_count": len(errors), "failure_reasons": errors,
            "cycle_ms": cycles, "chunk_ms": chunks,
            "measurement_scope": "local Go gateway HTTP and isolated Redis reader; no Rust evaluator or feed process",
            "feed_reserve_basis": "no feed or broker process in isolated fixture path",
            "retry_basis": "one HTTP attempt per job per sample; no retry path in runner"}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", type=Path, required=True)
    workload_group = parser.add_mutually_exclusive_group(required=True)
    workload_group.add_argument("--workload", type=Path)
    workload_group.add_argument("--workload-replay", type=Path)
    parser.add_argument("--policy", type=Path, required=True)
    parser.add_argument("--output", type=Path, required=True)
    parser.add_argument("--log-dir", type=Path, required=True)
    args = parser.parse_args()
    args.log_dir = args.log_dir.resolve()
    if os.environ.get("REDIS_TEST_URL") != REDIS_URL:
        raise SystemExit("REDIS_TEST_URL must be redis://127.0.0.1:6416/14")
    raw_workload = capture_bytes(args.workload_replay) if args.workload_replay else args.workload.read_bytes()
    raw_policy = args.policy.read_bytes()
    if args.workload_replay:
        workload = load_capture(args.workload_replay)
    else:
        workload = json.loads(raw_workload)
        if workload.get("source_kind") != "replay_substitute_no_operational_capture":
            raise SystemExit("unsupported workload")
    rows = {size: [row for row in workload["cycles"] if row["symbols"] == size]
            for size in (50, 100, 200)}
    rdb = redis.Redis.from_url(REDIS_URL, socket_timeout=5)
    rdb.ping()
    args.log_dir.mkdir(parents=True, exist_ok=True)
    points = []
    try:
        rdb.flushdb()
        print("FLUSHDB before; DB 14", flush=True)
        pipe = rdb.pipeline()
        pipe.hset("md:feed:status", "feed_mode", "krx")
        for index, code in enumerate(rows[200][0]["codes"]):
            for bar_index in range(120):
                price = 1000 + index + bar_index/100
                bar = {"ts": 1789948800 + bar_index*60, "o": price, "h": price+1,
                       "l": price-1, "c": price+.5, "v": 100+bar_index,
                       "s": "regular", "source": "n14-r13-fixture",
                       "capture_coverage": "complete", "finality": "final"}
                pipe.rpush(f"md:candle:{code}:1m", json.dumps(bar, separators=(",", ":")))
        pipe.execute()
        print(f"seeded {rdb.dbsize()} keys; prefixes md:feed:status, md:candle:*:1m", flush=True)
        for size in (50, 100, 200):
            for phase in ("cold", "warm"):
                for jobs in (1, 2):
                    key = f"{size}-{phase}-{jobs}"
                    try:
                        point = cell(args.binary.resolve(), args.log_dir / key, rdb, rows[size], phase, jobs,
                                     replay=bool(args.workload_replay))
                    except Exception as exc:
                        point = {"symbols": size, "phase": phase, "jobs": jobs,
                                 "measurement_error": f"{type(exc).__name__}: {exc}"}
                    points.append(point)
                    print(json.dumps({"cell": key, "samples": point.get("samples"),
                                      "error": point.get("measurement_error"),
                                      "cycle_p95_ms": point.get("cycle_p95_ms")}), flush=True)
    finally:
        rdb.flushdb()
        print(f"FLUSHDB after; DB 14 keys={rdb.dbsize()}", flush=True)
        rdb.close()
        args.output.write_text(json.dumps({"schema_version": 1,
            "workload_sha256": hashlib.sha256(raw_workload).hexdigest(),
            "policy_sha256": hashlib.sha256(raw_policy).hexdigest(),
            "redis": REDIS_URL, "keys": ["md:feed:status", "md:candle:*:1m"],
            "cells": points}, indent=2) + "\n")


if __name__ == "__main__":
    main()
