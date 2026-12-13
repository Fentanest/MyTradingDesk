"""공용 유니버스 스냅샷 계약(WTS #141 / BT #82). 스키마 바이트·필드 계약만 확인한다."""
from __future__ import annotations

import json
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
SCHEMA = ROOT / "contracts/universe/universe-snapshot.schema.json"


def _schema() -> dict:
    return json.loads(SCHEMA.read_text(encoding="utf-8"))


def test_schema_identity_and_required_fields():
    schema = _schema()
    assert schema["$schema"] == "https://json-schema.org/draft/2020-12/schema"
    assert schema["$id"].endswith("/contracts/universe/universe-snapshot.schema.json")
    assert schema["additionalProperties"] is False
    assert schema["required"] == [
        "schema_version", "id", "name", "market", "kind", "created_at", "symbols",
    ]
    props = schema["properties"]
    assert props["schema_version"] == {"const": "1.0"}
    assert props["market"]["enum"] == ["kr", "us"]
    assert props["kind"]["enum"] == ["static_pit", "current_snapshot"]


def test_symbols_contract():
    symbols = _schema()["properties"]["symbols"]
    assert symbols["minItems"] == 1
    item = symbols["items"]
    assert item["required"] == ["code"]
    assert item["additionalProperties"] is False
    assert set(item["properties"]) == {"code", "name", "exchange", "exchange_name"}
    assert item["properties"]["code"]["maxLength"] == 32


def test_schema_is_valid_draft_2020_12():
    jsonschema = __import__("pytest").importorskip("jsonschema")
    jsonschema.Draft202012Validator.check_schema(_schema())
