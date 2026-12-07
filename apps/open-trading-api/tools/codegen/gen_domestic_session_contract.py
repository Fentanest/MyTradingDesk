#!/usr/bin/env python3
"""Copy canonical session admission contracts into isolated build contexts."""

from __future__ import annotations

import json
import sys
from pathlib import Path


ROOT = Path(__file__).resolve().parents[2]
SOURCE = ROOT / "contracts/domestic-session-contract.json"
OUTPUTS = (
    ROOT / "strategy_builder/frontend/src/generated/domestic-session-contract.json",
    ROOT / "ls-market-feed/generated/domestic-session-contract.json",
)


def main() -> int:
    if sys.argv[1:] not in ([], ["--check"]):
        raise SystemExit("usage: gen_domestic_session_contract.py [--check]")
    reservation_source = ROOT / "contracts/kis-us-reservation-contract.json"
    reservation_output = ROOT / "strategy_builder/frontend/src/generated/kis-us-reservation-contract.json"
    broker_source = ROOT / "contracts/us-broker-order-window-contract.json"
    broker_output = ROOT / "strategy_builder/frontend/src/generated/us-broker-order-window-contract.json"
    source = SOURCE.read_bytes()
    payload = json.loads(source)
    if payload.get("version") != 3 or payload.get("timezone") != "Asia/Seoul":
        raise SystemExit("canonical domestic session contract must be version 3 / Asia/Seoul")
    broker_payload = json.loads(broker_source.read_bytes())
    if (
        broker_payload.get("version") != 1
        or broker_payload.get("timezone") != "America/New_York"
        or broker_payload.get("extends") != "us-session-contract.json"
    ):
        raise SystemExit("broker order window contract must be version 1 / America/New_York / extends us-session-contract.json")

    check = sys.argv[1:] == ["--check"]
    mismatches: list[str] = []
    mirrors = [(o, source) for o in OUTPUTS] + [
        (reservation_output, reservation_source.read_bytes()),
        (broker_output, broker_source.read_bytes()),
    ]
    for output, content in mirrors:
        if check:
            if not output.is_file() or output.read_bytes() != content:
                mismatches.append(output.relative_to(ROOT).as_posix())
        else:
            output.parent.mkdir(parents=True, exist_ok=True)
            output.write_bytes(content)
    if mismatches:
        print(json.dumps({"mismatches": mismatches}, ensure_ascii=False))
        return 1
    print(f"domestic session contract mirrors: outputs={len(mirrors)} check={check}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
