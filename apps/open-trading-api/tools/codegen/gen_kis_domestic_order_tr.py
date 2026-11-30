#!/usr/bin/env python3
"""Mirror the explicit domestic KIS order TR matrix into isolated builds."""

import argparse
import json
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
OUTPUTS = (
    ROOT / "api-gateway-go/handlers/generated_kis_domestic_order_tr.json",
    ROOT / "order-guard-go/generated_kis_domestic_order_tr.json",
    ROOT / "core-engine-rust/src/generated_kis_domestic_order_tr.json",
)
SELECTORS = {
    "domestic_stock.order_cash": {"buy", "sell"},
    "domestic_stock.order_credit": {"buy", "sell"},
    "domestic_stock.order_rvsecncl": {"default"},
    "domestic_futureoption.order": {"day", "night"},
    "domestic_futureoption.order_rvsecncl": {"day", "night"},
}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--check", action="store_true")
    check = parser.parse_args().check
    registry = json.loads((ROOT / "tr_registry.json").read_text())["entries"]
    matrix = {}
    for key, selectors in SELECTORS.items():
        entry = registry[key]
        rows = entry["routing"]["tr_id_matrix"]
        if rows.keys() != selectors:
            raise SystemExit(f"{key}: missing or unexpected TR selectors")
        for selector, row in rows.items():
            if row.keys() != {"real", "paper"} or not (
                isinstance(row["real"], str) and row["real"] and isinstance(row["paper"], str)
            ):
                raise SystemExit(f"{key}.{selector}: invalid TR pair")
        matrix[entry["api_url"]] = rows

    raw = (json.dumps(matrix, indent=2) + "\n").encode()
    for path in OUTPUTS:
        if check:
            if not path.is_file() or path.read_bytes() != raw:
                raise SystemExit(f"Domestic TR mirror mismatch: {path.relative_to(ROOT)}")
        else:
            path.write_bytes(raw)
    print(f"KIS domestic TR matrix: entries={len(matrix)} mirrors={len(OUTPUTS)} check={check}")


if __name__ == "__main__":
    main()
