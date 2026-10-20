"""MK-4 credential ownership and cross-language reservation wiring (no real env)."""
from __future__ import annotations

import importlib.util
from pathlib import Path

import yaml

from .conftest import normalize_source

ROOT = Path(__file__).resolve().parents[2]


def test_wts_single_kis_owner_materializer_and_shared_mounts(tmp_path):
    spec = importlib.util.spec_from_file_location("mk4_materializer", ROOT / "scripts/materialize-owner-secret-files.py")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    mapping = module.SERVICE_MAPPINGS["api-gateway"]
    assert not any(name.startswith("KIS_WS_") for name in mapping)
    for name, filename in (("KIS_PROD_APP", "kis-prod-app"), ("KIS_PROD_SEC", "kis-prod-sec")):
        assert mapping[name] == filename
        target = tmp_path / filename
        module.atomic_write_secret(target, "synthetic-prod")
        assert target.read_text() == "synthetic-prod"
        assert target.stat().st_mode & 0o777 == 0o600
    services = yaml.safe_load((ROOT / "docker-compose.yml").read_text())["services"]
    shared = "${SHARED_DATA_DIR:-./data/shared}:/app/data/shared"
    for owner in ("api-gateway", "core-engine"):
        assert shared in services[owner]["volumes"]
    assert "./data/secrets/api-gateway:/run/secrets/api-gateway:ro" in services["api-gateway"]["volumes"]


def test_mk4_reservation_is_wired_at_both_token_owners():
    go = (ROOT / "apps/open-trading-api/api-gateway-go/auth/auth.go").read_text()
    go_res = (ROOT / "apps/open-trading-api/api-gateway-go/auth/issuance.go").read_text()
    rust = (ROOT / "apps/open-trading-api/core-engine-rust/src/kis_auth.rs").read_text()
    assert "m.reserveTokenIssue(appKey)" in go
    assert '"shared", "kis-token-issuance"' in go_res
    assert '.join("shared/kis-token-issuance")' in rust
    assert normalize_source('Reservation::acquire(&dir, &reservation_key)', language="rust") in normalize_source(rust, language="rust")
    assert normalize_source('require_kis_execution_origin(origin)?', language="rust") in normalize_source(rust, language="rust")
    assert "KISApp2" not in rust and "KIS_WS_APP_2" not in rust
