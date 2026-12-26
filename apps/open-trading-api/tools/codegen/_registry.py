"""Shared registry loading and route grouping for open-trading-api codegen."""

from __future__ import annotations

import json
from pathlib import Path

SPECIAL_ROUTE_OVERRIDES = {
    ("domestic_stock", "inquire_price"): "price",
    ("domestic_stock", "inquire_asking_price_exp_ccn"): "orderbook",
    ("domestic_stock", "inquire_daily_itemchartprice"): "daily",
}


def load_entries(path: Path) -> dict[str, dict]:
    payload = json.loads(path.read_text(encoding="utf-8"))
    return payload["entries"]


load_registry = load_entries


def kebab(name: str) -> str:
    return name.replace("_", "-")


def route_path(category: str, slug: str) -> str:
    return SPECIAL_ROUTE_OVERRIDES.get((category, slug), kebab(slug))


def route_group(entry: dict) -> str | None:
    if entry.get("protocol") != "rest":
        return None
    method = entry.get("method")
    owner = entry.get("owner")
    if method == "POST" and owner == "rust-engine":
        return "order"
    if method != "GET" or owner != "go-gateway":
        return None
    api_url = entry.get("api_url") or ""
    if "/trading/" in api_url:
        return "account"
    return "quote"
