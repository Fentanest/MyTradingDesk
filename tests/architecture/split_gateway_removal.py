"""P4-c: removed gateway entrypoints and single PROD transport ownership."""
from pathlib import Path

from .conftest import normalize_source

ROOT = Path(__file__).resolve().parents[2]
GATEWAY = ROOT / "apps/open-trading-api/api-gateway-go"
COORDINATOR = ROOT / "apps/open-trading-api/ls-coordinator"
