#!/usr/bin/env python3
"""N9-13 offline benchmark runner. Uses a captured Rust test executable, never
boots EngineState::new, production supervisors, auth, or a compose service.
Baseline and later N9-12 runs share the same fixture and sample count. No curve
extrapolation or universe-limit decision belongs in this script.
"""
import argparse
import hashlib
import json
import os
from pathlib import Path
import resource
import subprocess
import time


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--binary", required=True, type=Path)
    parser.add_argument("--output", required=True, type=Path)
    parser.add_argument("--cycles", type=int, default=20)
    parser.add_argument("--metrics", choices=["on", "off"], default="on")
    args = parser.parse_args()
    args.output.mkdir(parents=True, exist_ok=False)
    with args.binary.open("rb") as binary:
        binary_sha256 = hashlib.file_digest(binary, "sha256").hexdigest()
    summary = []
    for symbols in [50, 100, 200]:
        target = args.output.resolve() / str(symbols)
        env = dict(os.environ, N913_SYMBOLS=str(symbols), N913_CYCLES=str(args.cycles),
                   N913_OUTPUT=str(target), N913_METRICS=args.metrics,
                   IMAGE_REVISION=binary_sha256[:40],
                   MARKET_CANDLE_BATCH_POLICY_JSON=json.dumps({
                       "revision": "n913-batch-fixture-v1",
                       "max_codes": 200,
                       "max_bars": 1560,
                       "max_body_bytes": 64 * 1024,
                       "max_response_bytes": 64 * 1024 * 1024,
                       "timeout_ms": 5000,
                       "concurrency": 2,
                   }, separators=(",", ":")))
        before = resource.getrusage(resource.RUSAGE_CHILDREN)
        start = time.monotonic()
        with (args.output / f"{symbols}.log").open("w") as log:
            subprocess.run([str(args.binary.resolve()), "n913_baseline_capture", "--ignored",
                            "--nocapture", "--test-threads=1"], env=env, stdout=log,
                           stderr=subprocess.STDOUT, check=True)
        after = resource.getrusage(resource.RUSAGE_CHILDREN)
        result = json.loads((target / "result.json").read_text())
        result["test_binary_sha256"] = binary_sha256
        result["revision_kind"] = "test_binary_sha256_prefix40"
        result["process_cpu_seconds"] = after.ru_utime + after.ru_stime - before.ru_utime - before.ru_stime
        result["process_wall_seconds"] = time.monotonic() - start
        summary.append(result)
        print(f"symbols={symbols} files={result['delta_files']} bytes={result['delta_bytes']} broker=0", flush=True)
    (args.output / "summary.json").write_text(json.dumps(summary, indent=2) + "\n")


if __name__ == "__main__":
    main()
