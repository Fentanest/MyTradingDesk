#!/usr/bin/env python3
"""Generate an OpenAPI document for registry-backed routes.

The default nested docs output remains intentionally absent. Track 9 invokes
this generator with temporary outputs, so relative and out-of-tree paths must
work; assuming every output was already absolute and below ROOT was rejected.
"""

from __future__ import annotations

import argparse
import json
from pathlib import Path
import sys

import yaml

_SCRIPT_DIR = Path(__file__).resolve().parent
if str(_SCRIPT_DIR) not in sys.path:
    sys.path.insert(0, str(_SCRIPT_DIR))

from _registry import kebab, load_entries, route_group, route_path  # noqa: E402

ROOT = Path(__file__).resolve().parents[2]
REGISTRY_PATH = ROOT / "tr_registry.json"
OUTPUT_PATH = ROOT / "docs/openapi.yaml"

CATEGORY_ROUTE_PREFIX = {
    "account": {
        "domestic_stock": "/api/domestic-stock/account",
        "overseas_stock": "/api/overseas-stock/account",
        "domestic_bond": "/api/domestic-bond/account",
        "domestic_futureoption": "/api/domestic-fo/account",
        "overseas_futureoption": "/api/overseas-fo/account",
    },
    "order": {
        "domestic_stock": "/api/domestic-stock/order",
        "overseas_stock": "/api/overseas-stock/order",
        "domestic_bond": "/api/domestic-bond/order",
        "domestic_futureoption": "/api/domestic-fo/order",
        "overseas_futureoption": "/api/overseas-fo/order",
    },
    "quote": {
        "domestic_stock": "/api/domestic-stock/quote",
        "overseas_stock": "/api/overseas-stock/quote",
        "domestic_bond": "/api/domestic-bond/quote",
        "domestic_futureoption": "/api/domestic-fo/quote",
        "overseas_futureoption": "/api/overseas-fo/quote",
        "elw": "/api/elw/quote",
        "etfetn": "/api/etfetn/quote",
    },
}

def exposed_entries(entries: dict[str, dict]) -> list[dict]:
    selected: list[dict] = []
    for entry in sorted(entries.values(), key=lambda item: (item["category"], item["slug"])):
        surface = route_group(entry)
        if surface is None:
            continue
        if entry.get("category") not in CATEGORY_ROUTE_PREFIX[surface]:
            continue
        selected.append(entry)
    return selected


def build_parameter(param: dict) -> dict:
    return {
        "name": param["name"],
        "in": "query",
        "required": bool(param.get("required", True)),
        "schema": {"type": "string"},
        "description": f"Registry source: {param.get('source', param['name'])}",
    }


def build_operation(entry: dict) -> dict:
    category = entry["category"]
    surface = route_group(entry) or "quote"
    slug = entry["slug"]
    path = f"{CATEGORY_ROUTE_PREFIX[surface][category]}/{route_path(category, slug)}"
    title = entry.get("title") or slug
    operation = {
        "tags": [f"{category}_{surface}"],
        "operationId": f"{category}_{surface}_{slug}",
        "summary": title,
        "description": (
            f"Registry-backed KIS proxy for `{entry.get('api_url')}`.\n\n"
            f"- TR_ID(real): `{(entry.get('tr_id') or {}).get('real', '')}`\n"
            f"- TR_ID(paper): `{(entry.get('tr_id') or {}).get('paper', '')}`\n"
            f"- Source: `{entry.get('source', {}).get('file', '')}`"
        ),
        "responses": {
            "200": {
                "description": "Normalized KIS envelope",
                "content": {
                    "application/json": {
                        "schema": {"$ref": "#/components/schemas/GeneratedEnvelope"}
                    }
                },
            }
        },
        "x-kis-api-url": entry.get("api_url"),
        "x-kis-tr-id": entry.get("tr_id"),
        "x-registry-key": entry.get("key"),
    }
    routing = entry.get("routing") or {}
    if routing.get("dynamic_tr_id"):
        selector_fields = routing.get("selector_fields") or []
        selector_text = ", ".join(selector_fields)
        operation["description"] += (
            "\n"
            f"- Runtime TR routing: dynamic\n"
            f"- Selector fields: `{selector_text}`\n"
            f"- Notes: {routing.get('description', 'runtime selects the final TR_ID')}"
        )
        operation["x-kis-runtime-routing"] = routing
    if surface == "order":
        operation["requestBody"] = {
            "required": False,
            "content": {
                "application/json": {
                    "schema": {
                        "type": "object",
                        "additionalProperties": True,
                    }
                }
            },
        }
    else:
        operation["parameters"] = [build_parameter(param) for param in entry.get("params", [])]
    method = "post" if surface == "order" else "get"
    return path, method, operation


def build_spec(entries: dict[str, dict]) -> dict:
    paths: dict[str, dict] = {}
    for entry in exposed_entries(entries):
        path, method, operation = build_operation(entry)
        paths[path] = {method: operation}

    paths["/api/realtime/catalog"] = {
        "get": {
            "tags": ["realtime_catalog"],
            "operationId": "realtime_catalog_list",
            "summary": "List websocket catalog entries",
            "description": "Registry-backed list of websocket TR metadata exposed by the Rust engine.",
            "parameters": [
                {
                    "name": "category",
                    "in": "query",
                    "required": False,
                    "schema": {"type": "string"},
                    "description": "Optional category filter (eg. domestic_stock)",
                },
                {
                    "name": "stream_kind",
                    "in": "query",
                    "required": False,
                    "schema": {
                        "type": "string",
                        "enum": [
                            "notice",
                            "trade",
                            "expected_trade",
                            "program_trade",
                            "market_status",
                            "member",
                            "nav",
                            "asking",
                            "other",
                        ],
                    },
                    "description": "Optional stream-kind filter",
                },
            ],
            "responses": {
                "200": {
                    "description": "Catalog response",
                    "content": {
                        "application/json": {
                            "schema": {
                                "type": "object",
                                "properties": {
                                    "status": {
                                        "type": "string",
                                        "enum": ["success", "error"],
                                    },
                                    "count": {"type": "integer"},
                                    "data": {"type": "array", "items": {"type": "object"}},
                                },
                            }
                        }
                    },
                }
            },
        },
    }
    paths["/api/realtime/catalog/{id}"] = {
        "get": {
            "tags": ["realtime_catalog"],
            "operationId": "realtime_catalog_entry",
            "summary": "Get websocket catalog entry",
            "description": "Lookup websocket TR metadata by key, slug, or tr_id.",
            "parameters": [
                {
                    "name": "id",
                    "in": "path",
                    "required": True,
                    "schema": {"type": "string"},
                    "description": "Catalog key, slug, or TR ID",
                },
            ],
            "responses": {
                "200": {
                    "description": "Catalog response",
                    "content": {
                        "application/json": {
                            "schema": {
                                "type": "object",
                                "properties": {
                                    "status": {
                                        "type": "string",
                                        "enum": ["success", "error"],
                                    },
                                    "data": {"type": "object"},
                                },
                            }
                        }
                    },
                },
                "404": {
                    "description": "Entry not found",
                    "content": {"application/json": {"schema": {"$ref": "#/components/schemas/GeneratedEnvelope"}}},
                },
            },
        },
    }

    return {
        "openapi": "3.1.0",
        "info": {
            "title": "Open Trading API Gateway",
            "version": "0.1.0",
            "description": (
                "Generated REST-surface OpenAPI document from `tr_registry.json`.\n"
                "This spec focuses on registry-backed GET quote/account endpoints "
                "exposed by the Go gateway."
            ),
        },
        "servers": [{"url": "http://localhost:2997"}],
        "paths": paths,
        "components": {
            "schemas": {
                "GeneratedEnvelope": {
                    "type": "object",
                    "properties": {
                        "status": {
                            "type": "string",
                            "enum": ["success", "error"],
                        },
                        "tr_id": {"type": "string"},
                        "data": {},
                        "message": {"type": "string"},
                        "error_code": {"type": "string"},
                        "retryable": {"type": "boolean"},
                        "hint": {"type": "string"},
                        "trace_id": {"type": "string"},
                        "upstream_status": {"type": "string"},
                        "warnings": {
                            "type": "array",
                            "items": {"type": "string"},
                        },
                        "page": {
                            "type": "object",
                            "properties": {
                                "tr_cont": {"type": "string"},
                                "next_keys": {
                                    "type": "object",
                                    "additionalProperties": {"type": "string"},
                                },
                            },
                        },
                        "kis_raw": {},
                    },
                    "required": ["status"],
                }
            },
            "requestBodies": {
                "GenericOrderBody": {
                    "required": False,
                    "content": {
                        "application/json": {
                            "schema": {
                                "type": "object",
                                "additionalProperties": True,
                            }
                        }
                    },
                }
            }
        },
    }


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--registry", type=Path, default=REGISTRY_PATH)
    parser.add_argument("--output", type=Path, default=OUTPUT_PATH)
    args = parser.parse_args()

    spec = build_spec(load_entries(args.registry))
    output = args.output.resolve()
    output.parent.mkdir(parents=True, exist_ok=True)
    output.write_text(
        yaml.safe_dump(spec, sort_keys=False, allow_unicode=True),
        encoding="utf-8",
    )
    try:
        display_path = output.relative_to(ROOT)
    except ValueError:
        display_path = output
    print(f"Wrote {display_path}")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
