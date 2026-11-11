from pathlib import Path

from intraday_validation_test_support import assert_intraday_watch_bot_metadata


REPO_ROOT = Path(__file__).resolve().parents[4]
DOC_PATH = REPO_ROOT / "docs/implementation-plan-20260605-intraday-strategy-watchbot-signal-pack.md"
MA20_TEMPLATE_PATH = REPO_ROOT / "apps/open-trading-api/backtester/templates_experimental/ma20_stoch_pullback_15m.kis.yaml"
ORB_TEMPLATE_PATH = REPO_ROOT / "apps/open-trading-api/backtester/templates_experimental/orb_supercycle_trail_15m.kis.yaml"
MATRIX_PATH = REPO_ROOT / "apps/open-trading-api/backtester/validation/intraday_preset_matrix.json"


def _read(path: Path) -> str:
    return path.read_text(encoding="utf-8")
